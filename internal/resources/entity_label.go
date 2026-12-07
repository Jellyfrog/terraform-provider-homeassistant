package resources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/toelke/terraform-provider-homeassistant/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*entityLabelResource)(nil)
	_ resource.ResourceWithImportState = (*entityLabelResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*entityLabelResource)(nil)
)

// NewEntityLabel returns the `homeassistant_entity_label` resource.
func NewEntityLabel() resource.Resource {
	return &entityLabelResource{}
}

type entityLabelResource struct {
	entities client.EntityRegistry
}

type entityLabelModel struct {
	ID       types.String   `tfsdk:"id"`
	EntityID types.String   `tfsdk:"entity_id"`
	LabelID  types.String   `tfsdk:"label_id"`
	Timeouts timeouts.Value `tfsdk:"timeouts"`
}

// lastSeenKey is the private state key of where Read last found the entity. Read does not write a
// rename made elsewhere to state, so after one, a `get` by `entity_id` misses and finding the
// entity by its registry ID takes a `list` of the whole registry. Read looks under the entity ID it
// last found the entity under instead, so that costs one `list` per rename, not one per Read.
const lastSeenKey = "last_seen"

// lastSeen is the registry ID and the entity ID under which Read last found the entity, and
// whether the entity lacked the label then.
type lastSeen struct {
	ID           string `json:"id"`
	EntityID     string `json:"entity_id"`
	LabelMissing bool   `json:"label_missing,omitempty"`
}

// readLastSeen returns where prior says Read last found the entity with registry ID id. ok is false
// if prior records nothing for that ID.
func readLastSeen(ctx context.Context, prior privateGetter, id string) (seen lastSeen, ok bool, diags diag.Diagnostics) {
	stored, diags := prior.GetKey(ctx, lastSeenKey)
	if len(stored) == 0 || json.Unmarshal(stored, &seen) != nil || seen.ID == "" || seen.ID != id {
		return lastSeen{}, false, diags
	}
	return seen, true, diags
}

func (r *entityLabelResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_entity_label"
}

func (r *entityLabelResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "One label on an entity. Unlike `labels` on `homeassistant_entity_settings`, it " +
			"leaves the entity's other labels alone, so labels set in the UI or by other " +
			"configurations stay. A label removed elsewhere shows as drift and is added " +
			"again. Destroying the resource removes the label, even if the entity had it before. Do " +
			"not combine it with `labels` on a `homeassistant_entity_settings` of the same entity: " +
			"that list removes the label on every apply, and this resource adds it back. Only " +
			"entities with a unique ID are in the entity registry and can have labels. The resource " +
			"follows the entity's registry ID, so the label stays on an entity renamed elsewhere, " +
			"and the plan stays empty; changing `entity_id` to the new name afterwards changes only " +
			"the state. Import with `<entity_id>/<label_id>`.",
		Attributes: map[string]schema.Attribute{
			"id": computedString("Registry ID of the entity. A rename does not change it."),
			"entity_id": schema.StringAttribute{
				Description: "Entity ID, e.g. `light.bedroom_ceiling`. It selects the entity; create " +
					"and update wait for the entity to appear in the registry. A rename made " +
					"elsewhere does not show as drift: the plan stays empty. Changing it moves the " +
					"label in place: to the entity with the new ID, or, if that is the same entity " +
					"renamed, nowhere. If this configuration renames the entity, take the new ID from " +
					"the resource that renames it, e.g. `homeassistant_entity_settings.washer.entity_id`: " +
					"then a failed rename does not move the label to another entity. Key several label " +
					"resources for one label by entity ID (`for_each`), not by position (`count`): a " +
					"resource that moves onto an entity that another one leaves in the same apply can " +
					"lose the label until the next apply.",
				Required: true,
			},
			"label_id": schema.StringAttribute{
				Description: "ID of the label, e.g. `homeassistant_label.backup.id`, not its name. " +
					"Changing it replaces the resource. Since Home Assistant 2026.12, the label must " +
					"exist.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				// Label IDs are slugs. Before 2026.12, HA stores any string as given, e.g. a name.
				Validators: []validator.String{slugValidator{}},
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{Create: true, Update: true}),
		},
	}
}

func (r *entityLabelResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	c := haClient(req, resp)
	if c == nil {
		return
	}
	r.entities = client.Entities(c.WS)
}

// find returns the registry entry of m: the one with m's registry ID, or, after an import, which
// has no ID yet, the one with m's entity ID. ok is false if there is none.
func (r *entityLabelResource) find(ctx context.Context, m entityLabelModel) (client.EntityEntry, bool, error) {
	if m.ID.ValueString() == "" {
		return r.entities.Get(ctx, m.EntityID.ValueString())
	}
	return r.entities.Find(ctx, m.ID.ValueString(), m.EntityID.ValueString())
}

// editLabels applies edit to the labels of m's entity, found by its registry ID, and writes them
// back under the entity's current entity ID if that changed them. It holds the entity's label lock
// throughout. found is false if the entity is not in the registry; changed reports whether edit
// changed the labels, so that they had to be written. If the write fails because the entity was
// renamed elsewhere since it was found, it finds the entity again and retries once.
func (r *entityLabelResource) editLabels(ctx context.Context, m entityLabelModel, edit func([]string, string) ([]string, bool)) (found, changed bool, err error) {
	defer lockLabels("entity:" + m.ID.ValueString())()
	entry, ok, err := r.find(ctx, m)
	if err != nil || !ok {
		return ok, false, err
	}
	for attempt := 0; ; attempt++ {
		labels, changed := edit(entry.Labels, m.LabelID.ValueString())
		if !changed {
			return true, false, nil
		}
		_, err = r.entities.Update(ctx, entry.EntityID, map[string]any{"labels": labels})
		if err == nil || attempt > 0 {
			return true, true, err
		}
		m.EntityID = types.StringValue(entry.EntityID)
		current, ok, findErr := r.find(ctx, m)
		if findErr != nil || !ok || current.EntityID == entry.EntityID {
			return true, true, err
		}
		entry = current
	}
}

// addLabel adds m's label to m's entity, which must be in the registry. added is false if the
// entity had the label already. It is true if the label was missing and written, also if the write
// failed: a write that fails once sent, e.g. on cancellation, may have added the label all the same.
func (r *entityLabelResource) addLabel(ctx context.Context, m entityLabelModel) (added bool, err error) {
	found, changed, err := r.editLabels(ctx, m, withLabel)
	if err == nil && !found {
		err = fmt.Errorf("entity %s is not in the entity registry", m.EntityID.ValueString())
	}
	return changed, err
}

// undoAdd takes m's label off m's entity again after addLabel added it, even if ctx is cancelled,
// and joins any error to err.
func (r *entityLabelResource) undoAdd(ctx context.Context, m entityLabelModel, err error) error {
	if undoErr := r.removeLabel(context.WithoutCancel(ctx), m); undoErr != nil {
		err = errors.Join(err, fmt.Errorf("removing it from %s again: %w", m.EntityID.ValueString(), undoErr))
	}
	return err
}

// removeLabel removes m's label from m's entity. An entity that is gone has no label left to
// remove. It is gone only if its registry ID is: a rename since the lookup is not.
func (r *entityLabelResource) removeLabel(ctx context.Context, m entityLabelModel) error {
	_, _, err := r.editLabels(ctx, m, withoutLabel)
	return client.IgnoreGone(ctx, err, func(ctx context.Context) (bool, error) {
		_, ok, err := r.find(ctx, m)
		return ok, err
	})
}

func (r *entityLabelResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan entityLabelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, diags := plan.Timeouts.Create(ctx, defaultSettingsCreateTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	entityID := plan.EntityID.ValueString()
	entry, err := awaitEntityEntry(ctx, r.entities, entityID, timeout, "create")
	if err != nil {
		resp.Diagnostics.AddError("Waiting for entity", client.ErrorDetail(err))
		return
	}
	plan.ID = types.StringValue(entry.ID)
	if _, err := r.addLabel(ctx, plan); err != nil {
		resp.Diagnostics.AddError("Adding label to entity", client.ErrorDetail(err))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *entityLabelResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state entityLabelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ok := r.read(ctx, &state, req.Private, resp.Private, &resp.Diagnostics)
	switch {
	case resp.Diagnostics.HasError():
	case !ok:
		resp.State.RemoveResource(ctx)
	default:
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
	}
}

// read refreshes state from the registry. ok is false if the entity is gone, or, on import, does
// not have the label. It looks for the entity under the entity ID that prior says Read last found it
// under, and records in private where it finds it now and whether it lacks the label.
func (r *entityLabelResource) read(ctx context.Context, state *entityLabelModel, prior privateGetter, private privateSetter, diags *diag.Diagnostics) (ok bool) {
	lookup := *state
	seen, known, getDiags := readLastSeen(ctx, prior, state.ID.ValueString())
	diags.Append(getDiags...)
	if known {
		lookup.EntityID = types.StringValue(seen.EntityID)
	}
	entry, ok, err := r.find(ctx, lookup)
	if err != nil {
		diags.AddError("Reading entity labels", client.ErrorDetail(err))
		return false
	}
	if !ok {
		return false
	}
	missing := !slices.Contains(entry.Labels, state.LabelID.ValueString())
	// An import of a label the entity does not have finds nothing to import.
	if missing && state.ID.ValueString() == "" {
		return false
	}
	// entity_id only selects the entity, so a rename made elsewhere is not written to state: the
	// next apply would move the label back to an entity ID that no longer exists. Only private
	// state follows it. For the same reason a label removed elsewhere keeps the resource: a
	// re-create would wait for the configured entity_id. Private state records it instead, and
	// ModifyPlan plans an update that adds the label again to the entity with this registry ID.
	state.ID = types.StringValue(entry.ID)
	value, _ := json.Marshal(lastSeen{ID: entry.ID, EntityID: entry.EntityID, LabelMissing: missing})
	diags.Append(private.SetKey(ctx, lastSeenKey, value)...)
	return true
}

// ModifyPlan plans an unknown registry `id` when `entity_id` changes, since the new entity ID may
// name another entity, and when Read found the entity without the label, so that Update adds it
// again.
func (r *entityLabelResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var planned, prior, id types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("entity_id"), &planned)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("entity_id"), &prior)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if planned.Equal(prior) && !labelMissing(ctx, req.Private, id.ValueString(), &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), types.StringUnknown())...)
}

// labelMissing reports whether prior says Read found the entity with registry ID id without the
// label.
func labelMissing(ctx context.Context, prior privateGetter, id string, diags *diag.Diagnostics) bool {
	seen, known, getDiags := readLastSeen(ctx, prior, id)
	diags.Append(getDiags...)
	return known && seen.LabelMissing
}

// Update moves the label when `entity_id` changes. If it is unchanged, or names the same entity,
// renamed elsewhere, the label is added to that entity again if it was removed elsewhere, found by
// its registry ID. Otherwise the label is added to the new entity first and then removed from the
// old one. If the removal fails, the label comes off the new entity
// again, if this update put it there, and the state keeps the old entity: the next apply retries
// the move. `label_id` forces replacement, so apart from that only `timeouts` can change.
func (r *entityLabelResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state entityLabelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID
	if !plan.EntityID.Equal(state.EntityID) {
		timeout, diags := plan.Timeouts.Update(ctx, defaultSettingsCreateTimeout)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		entityID := plan.EntityID.ValueString()
		entry, err := awaitEntityEntry(ctx, r.entities, entityID, timeout, "update")
		if err != nil {
			resp.Diagnostics.AddError("Waiting for entity", client.ErrorDetail(err))
			return
		}
		plan.ID = types.StringValue(entry.ID)
		if entry.ID != state.ID.ValueString() {
			added, err := r.addLabel(ctx, plan)
			if err != nil {
				// The state keeps the old entity: a failed write may have added the label all the
				// same, and nothing would record it.
				if added {
					err = r.undoAdd(ctx, plan, err)
				}
				resp.Diagnostics.AddError("Adding label to entity", client.ErrorDetail(err))
				resp.State.Raw = req.State.Raw
				return
			}
			if err := r.removeLabel(ctx, state); err != nil {
				// The state keeps the old entity, so the next apply moves the label again. Until
				// then nothing records the label that this update added to the new entity, and a
				// destroy would leave it there: so it comes off again, even if ctx is cancelled.
				if added {
					err = r.undoAdd(ctx, plan, err)
				}
				resp.Diagnostics.AddError("Removing label from the previous entity",
					fmt.Sprintf("The label could not be removed from %s, so the state keeps that entity "+
						"and the next apply moves the label again: %s",
						state.EntityID.ValueString(), client.ErrorDetail(err)))
				resp.State.Raw = req.State.Raw
				return
			}
			resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
			return
		}
	}
	// The same entity: put the label back if it was removed elsewhere.
	if _, err := r.addLabel(ctx, plan); err != nil {
		resp.Diagnostics.AddError("Adding label to entity", client.ErrorDetail(err))
		resp.State.Raw = req.State.Raw
		return
	}
	clearLabelMissing(ctx, req.Private, resp.Private, plan.ID.ValueString(), &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// clearLabelMissing records in private that the entity with registry ID id has the label again,
// if prior says Read found it without, so that a plan without refresh plans no update for it.
func clearLabelMissing(ctx context.Context, prior privateGetter, private privateSetter, id string, diags *diag.Diagnostics) {
	seen, known, getDiags := readLastSeen(ctx, prior, id)
	diags.Append(getDiags...)
	if !known || !seen.LabelMissing {
		return
	}
	seen.LabelMissing = false
	value, _ := json.Marshal(seen)
	diags.Append(private.SetKey(ctx, lastSeenKey, value)...)
}

func (r *entityLabelResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state entityLabelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.removeLabel(ctx, state); err != nil {
		resp.Diagnostics.AddError("Removing label from entity", client.ErrorDetail(err))
	}
}

func (r *entityLabelResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importLabel(ctx, req, resp, "entity_id")
}

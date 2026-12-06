package resources

import (
	"context"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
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
					"elsewhere later is not drift. Changing it moves the label in place: to the " +
					"entity with the new ID, or, if that is the same entity renamed, nowhere.",
				Required: true,
			},
			"label_id": schema.StringAttribute{
				Description: "ID of the label, e.g. `homeassistant_label.backup.id`. Changing it " +
					"replaces the resource. Since Home Assistant 2026.12, the label must exist.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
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
// throughout. found is false if the entity is not in the registry. If the write fails because the
// entity was renamed elsewhere since it was found, it finds the entity again and retries once.
func (r *entityLabelResource) editLabels(ctx context.Context, m entityLabelModel, edit func([]string, string) ([]string, bool)) (found bool, err error) {
	defer lockLabels("entity:" + m.ID.ValueString())()
	entry, ok, err := r.find(ctx, m)
	if err != nil || !ok {
		return ok, err
	}
	for attempt := 0; ; attempt++ {
		labels, changed := edit(entry.Labels, m.LabelID.ValueString())
		if !changed {
			return true, nil
		}
		_, err = r.entities.Update(ctx, entry.EntityID, map[string]any{"labels": labels})
		if err == nil || attempt > 0 {
			return true, err
		}
		m.EntityID = types.StringValue(entry.EntityID)
		current, ok, findErr := r.find(ctx, m)
		if findErr != nil || !ok || current.EntityID == entry.EntityID {
			return true, err
		}
		entry = current
	}
}

// addLabel adds m's label to m's entity, which must be in the registry.
func (r *entityLabelResource) addLabel(ctx context.Context, m entityLabelModel) error {
	found, err := r.editLabels(ctx, m, withLabel)
	if err == nil && !found {
		err = fmt.Errorf("entity %s is not in the entity registry", m.EntityID.ValueString())
	}
	return err
}

// removeLabel removes m's label from m's entity. An entity that is gone has no label left to
// remove. It is gone only if its registry ID is: a rename since the lookup is not.
func (r *entityLabelResource) removeLabel(ctx context.Context, m entityLabelModel) error {
	_, err := r.editLabels(ctx, m, withoutLabel)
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
	entry, err := awaitEntityEntry(ctx, r.entities, entityID, timeout)
	if err != nil {
		resp.Diagnostics.AddError("Waiting for entity", client.ErrorDetail(err))
		return
	}
	plan.ID = types.StringValue(entry.ID)
	if err := r.addLabel(ctx, plan); err != nil {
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

	entry, ok, err := r.find(ctx, state)
	if err != nil {
		resp.Diagnostics.AddError("Reading entity labels", client.ErrorDetail(err))
		return
	}
	// A label removed elsewhere is drift: the next plan adds it again.
	if !ok || !slices.Contains(entry.Labels, state.LabelID.ValueString()) {
		resp.State.RemoveResource(ctx)
		return
	}
	// entity_id only selects the entity, so a rename made elsewhere is not written to state: the
	// next apply would move the label back to an entity ID that no longer exists.
	state.ID = types.StringValue(entry.ID)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// ModifyPlan plans an unknown registry `id` when `entity_id` changes: the new entity ID may name
// another entity.
func (r *entityLabelResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var planned, prior types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("entity_id"), &planned)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("entity_id"), &prior)...)
	if resp.Diagnostics.HasError() || planned.Equal(prior) {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), types.StringUnknown())...)
}

// Update moves the label when `entity_id` changes. If the new entity ID names the same
// entity, renamed elsewhere, only the state changes. Otherwise the label is added to the new entity
// first and then removed from the old one, so it is never on neither. `label_id` forces
// replacement, so apart from that only `timeouts` can change.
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
		entry, err := awaitEntityEntry(ctx, r.entities, entityID, timeout)
		if err != nil {
			resp.Diagnostics.AddError("Waiting for entity", client.ErrorDetail(err))
			return
		}
		plan.ID = types.StringValue(entry.ID)
		if entry.ID != state.ID.ValueString() {
			if err := r.addLabel(ctx, plan); err != nil {
				resp.Diagnostics.AddError("Adding label to entity", client.ErrorDetail(err))
				resp.State.Raw = req.State.Raw
				return
			}
			if err := r.removeLabel(ctx, state); err != nil {
				// The state stays on the old entity, so the next apply moves the label again: adding
				// it to the new entity is then a no-op, and removing it from the old one is retried.
				resp.Diagnostics.AddError("Removing label from the previous entity",
					fmt.Sprintf("The label is on %s now, but could not be removed from %s: %s",
						entityID, state.EntityID.ValueString(), client.ErrorDetail(err)))
				resp.State.Raw = req.State.Raw
				return
			}
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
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

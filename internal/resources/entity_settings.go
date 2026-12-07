package resources

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/boolvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/toelke/terraform-provider-homeassistant/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*entitySettingsResource)(nil)
	_ resource.ResourceWithImportState = (*entitySettingsResource)(nil)
)

// defaultSettingsCreateTimeout is how long create waits for the registry entry to appear
// (ADR-0010).
const defaultSettingsCreateTimeout = 60 * time.Second

// NewEntitySettings returns the `homeassistant_entity_settings` resource.
func NewEntitySettings() resource.Resource {
	return &entitySettingsResource{}
}

type entitySettingsResource struct {
	entities client.EntityRegistry
}

type entitySettingsModel struct {
	ID                 types.String   `tfsdk:"id"`
	EntityID           types.String   `tfsdk:"entity_id"`
	Name               types.String   `tfsdk:"name"`
	UseIntegrationName types.Bool     `tfsdk:"use_integration_name"`
	Icon               types.String   `tfsdk:"icon"`
	AreaID             types.String   `tfsdk:"area_id"`
	InheritArea        types.Bool     `tfsdk:"inherit_area"`
	Labels             types.Set      `tfsdk:"labels"`
	Hidden             types.Bool     `tfsdk:"hidden"`
	Disabled           types.Bool     `tfsdk:"disabled"`
	Platform           types.String   `tfsdk:"platform"`
	DeviceID           types.String   `tfsdk:"device_id"`
	OriginalName       types.String   `tfsdk:"original_name"`
	Timeouts           timeouts.Value `tfsdk:"timeouts"`
}

func (r *entitySettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_entity_settings"
}

func (r *entitySettingsResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Settings of an entity that an integration owns, as in the entity settings " +
			"dialog: name, icon, area, labels, hidden, disabled. Only the attributes you set are " +
			"managed; changes made elsewhere to the others cause no diff. Destroying the resource " +
			"resets the attributes you set to Home Assistant's defaults and leaves the entity in " +
			"place. Values from before Tofu managed the entity are not restored. Only entities with " +
			"a unique ID are in the entity registry and can be managed. The resource follows the " +
			"entity's registry ID, so a rename in the UI shows as a change of `entity_id`. Import " +
			"with the entity ID; the first plan after an import sets the configured attributes.",
		Attributes: map[string]schema.Attribute{
			"id": computedString("Registry ID of the entity. A rename does not change it."),
			"entity_id": schema.StringAttribute{
				Description: "Entity ID, e.g. `light.bedroom_ceiling`. Create waits for the " +
					"entity to appear in the registry. Changing it afterwards renames the entity, " +
					"within its domain; destroying the resource does not rename it back. To manage " +
					"another entity instead, or one in another domain, replace the resource with " +
					"`tofu apply -replace`.",
				Required: true,
			},
			"name": schema.StringAttribute{
				Description: "Name that overrides the integration's. Unsetting it goes back to " +
					"the integration's name. Since Home Assistant 2026.11, Home Assistant shows the " +
					"device name in front of it, as it does for the integration's name, unless the " +
					"entity has an area of its own. Leave the device name out then (`Power`, not " +
					"`Kitchen Lamp Power`). To make sure the entity has no name of its own, set " +
					"`use_integration_name` instead.",
				Optional: true,
			},
			"use_integration_name": schema.BoolAttribute{
				Description: "`true` makes sure the entity has no name of its own, so Home Assistant " +
					"shows the integration's name (since 2026.11, after the device name; the device's " +
					"main entity shows only the device name). A name set elsewhere, including the " +
					"empty name that the 2026.11 upgrade leaves when a name equals the device name, " +
					"shows as drift and is cleared. Only `true` is allowed; leave it out to not manage " +
					"the name. Conflicts with `name` (ADR-0030).",
				Optional: true,
				Validators: []validator.Bool{
					onlyTrue{},
					boolvalidator.ConflictsWith(path.MatchRoot("name")),
				},
			},
			"icon": schema.StringAttribute{
				Description: "Icon that overrides the integration's, e.g. `mdi:ceiling-light`.",
				Optional:    true,
			},
			"area_id": schema.StringAttribute{
				Description: "ID of the entity's area, e.g. `homeassistant_area.bedroom.id`. " +
					"Unsetting it makes the entity inherit its device's area. To make sure the entity " +
					"has no area of its own, set `inherit_area` instead.",
				Optional: true,
			},
			"inherit_area": schema.BoolAttribute{
				Description: "`true` makes sure the entity has no area of its own, so it inherits its " +
					"device's area. An area set elsewhere shows as drift and is cleared. Only `true` " +
					"is allowed; leave it out to not manage the area. Conflicts with `area_id` " +
					"(ADR-0030).",
				Optional: true,
				Validators: []validator.Bool{
					onlyTrue{},
					boolvalidator.ConflictsWith(path.MatchRoot("area_id")),
				},
			},
			"labels": schema.SetAttribute{
				Description: "IDs of the labels on the entity. When set, this is the complete " +
					"list: labels added elsewhere are removed. Unsetting it removes every label. To " +
					"add single labels and keep the others, use `homeassistant_entity_label` " +
					"instead. To switch without losing labels, unset `labels` and add the label " +
					"resources, then, before applying, run `tofu state rm` and `tofu import` on " +
					"this resource, so that it no longer manages the list.",
				ElementType: types.StringType,
				Optional:    true,
			},
			"hidden": schema.BoolAttribute{
				Description: "Whether the user hides the entity. Reads `false` when it is " +
					"visible or hidden by its integration. `false` unhides an entity the user " +
					"hid, but leaves one hidden by its integration hidden.",
				Optional: true,
			},
			"disabled": schema.BoolAttribute{
				Description: "Whether the user disables the entity. Reads `false` when it is " +
					"enabled or disabled by its integration or device. `false` enables an entity " +
					"the user disabled, but leaves one disabled by its integration or device disabled.",
				Optional: true,
			},
			"platform":      computedString("Integration that owns the entity, e.g. `hue`."),
			"device_id":     computedString("ID of the entity's device, if it has one."),
			"original_name": computedString("Name the integration gives the entity."),
			"timeouts":      timeouts.Attributes(ctx, timeouts.Opts{Create: true}),
		},
	}
}

func (r *entitySettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	c := haClient(req, resp)
	if c == nil {
		return
	}
	r.entities = client.Entities(c.WS)
}

// changes returns the registry fields that turn from into to: those set in to that differ from
// from, and those set only in from, reset to their defaults. Unset attributes are left out, so
// only configured fields are ever written (ADR-0010). Hidden and disabled follow flagChange, so
// from must hold their registry values where to sets them (withRegistryFlags).
func (to entitySettingsModel) changes(ctx context.Context, from entitySettingsModel) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	fields := map[string]any{}
	fieldChange(fields, "name", to.Name, from.Name, func() any { return to.Name.ValueStringPointer() }, nil)
	fieldChange(fields, "icon", to.Icon, from.Icon, func() any { return to.Icon.ValueStringPointer() }, nil)
	fieldChange(fields, "area_id", to.AreaID, from.AreaID, func() any { return to.AreaID.ValueStringPointer() }, nil)
	clearChange(fields, "name", to.UseIntegrationName, from.UseIntegrationName)
	clearChange(fields, "area_id", to.InheritArea, from.InheritArea)
	fieldChange(fields, "labels", to.Labels, from.Labels, func() any {
		labels := []string{}
		diags.Append(to.Labels.ElementsAs(ctx, &labels, false)...)
		return labels
	}, []string{})
	flagChange(fields, "hidden_by", to.Hidden, from.Hidden)
	flagChange(fields, "disabled_by", to.Disabled, from.Disabled)
	return fields, diags
}

// needsRegistryFlags reports whether withRegistryFlags needs the entry to turn from into to.
func (to entitySettingsModel) needsRegistryFlags(from entitySettingsModel) bool {
	return needsRegistryFlag(to.Hidden, from.Hidden) || needsRegistryFlag(to.Disabled, from.Disabled)
}

// withRegistryFlags returns from with the flags that to sets and from does not taken from e.
func (to entitySettingsModel) withRegistryFlags(from entitySettingsModel, e client.EntityEntry) entitySettingsModel {
	from.Hidden = registryFlag(to.Hidden, from.Hidden, e.HiddenBy)
	from.Disabled = registryFlag(to.Disabled, from.Disabled, e.DisabledBy)
	return from
}

// refresh reads e into m: the computed attributes, and the settable ones that m manages.
func (m *entitySettingsModel) refresh(ctx context.Context, e client.EntityEntry) diag.Diagnostics {
	var diags diag.Diagnostics
	m.EntityID = types.StringValue(e.EntityID)
	m.computedFrom(e)
	if !m.Name.IsNull() {
		m.Name = types.StringPointerValue(e.Name)
	}
	if !m.UseIntegrationName.IsNull() {
		m.UseIntegrationName = types.BoolValue(e.Name == nil)
	}
	if !m.Icon.IsNull() {
		m.Icon = types.StringPointerValue(e.Icon)
	}
	if !m.AreaID.IsNull() {
		m.AreaID = types.StringPointerValue(e.AreaID)
	}
	if !m.InheritArea.IsNull() {
		m.InheritArea = types.BoolValue(e.AreaID == nil)
	}
	if !m.Labels.IsNull() {
		m.Labels, diags = types.SetValueFrom(ctx, types.StringType, append([]string{}, e.Labels...))
	}
	if !m.Hidden.IsNull() {
		m.Hidden = types.BoolValue(userFlag(e.HiddenBy))
	}
	if !m.Disabled.IsNull() {
		m.Disabled = types.BoolValue(userFlag(e.DisabledBy))
	}
	return diags
}

// computedFrom sets m's computed attributes from e and leaves the settable ones alone.
func (m *entitySettingsModel) computedFrom(e client.EntityEntry) {
	m.ID = types.StringValue(e.ID)
	m.Platform = types.StringValue(e.Platform)
	m.DeviceID = types.StringPointerValue(e.DeviceID)
	m.OriginalName = types.StringPointerValue(e.OriginalName)
}

// awaitEntityEntry polls the entity registry until entityID is in it, for at most timeout, which
// the `timeouts` attribute timeoutName (`create` or `update`) sets. The settings and label
// resources wait for their entity this way.
func awaitEntityEntry(ctx context.Context, entities client.EntityRegistry, entityID string, timeout time.Duration, timeoutName string) (client.EntityEntry, error) {
	return awaitRegistry(ctx, timeout, func(ctx context.Context) (client.EntityEntry, bool, error) {
		return entities.Get(ctx, entityID)
	}, fmt.Errorf("entity %s did not appear in the entity registry within %s.\n\n"+
		"Check that the entity ID is correct and that the integration providing it is set up. "+
		"Entities without a unique ID are never in the registry and cannot be managed. If the "+
		"integration needs longer, raise `timeouts.%s`", entityID, timeout, timeoutName))
}

func (r *entitySettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan entitySettingsModel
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
	fields, diags := plan.changes(ctx, plan.withRegistryFlags(entitySettingsModel{}, entry))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(fields) > 0 {
		if entry, err = r.entities.Update(ctx, entityID, fields); err != nil {
			resp.Diagnostics.AddError("Updating entity settings", client.ErrorDetail(err))
			return
		}
	}

	plan.computedFrom(entry)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *entitySettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state entitySettingsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	entry, ok, err := r.find(ctx, state)
	if err != nil {
		resp.Diagnostics.AddError("Reading entity settings", client.ErrorDetail(err))
		return
	}
	if !ok {
		resp.State.RemoveResource(ctx)
		return
	}

	resp.Diagnostics.Append(state.refresh(ctx, entry)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// find returns the registry entry of m: the one with m's ID, or, for state written before
// ADR-0025 without an ID, the one with m's entity ID. ok is false if there is none.
func (r *entitySettingsResource) find(ctx context.Context, m entitySettingsModel) (client.EntityEntry, bool, error) {
	if m.ID.ValueString() == "" {
		return r.entities.Get(ctx, m.EntityID.ValueString())
	}
	return r.entities.Find(ctx, m.ID.ValueString(), m.EntityID.ValueString())
}

func (r *entitySettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state entitySettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The entity is found by its registry ID: the entity ID in state is stale after a rename since
	// the last refresh (`-refresh=false`), and may even be another entity's by now.
	current, ok, err := r.find(ctx, state)
	if err == nil && !ok {
		err = fmt.Errorf("entity %s is not in the entity registry", state.EntityID.ValueString())
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading entity settings", client.ErrorDetail(err))
		return
	}
	entityID := current.EntityID
	from := state
	if plan.needsRegistryFlags(state) {
		from = plan.withRegistryFlags(state, current)
	}
	fields, diags := plan.changes(ctx, from)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	newEntityID := plan.EntityID.ValueString()
	if newEntityID != entityID {
		fields["new_entity_id"] = newEntityID
	}

	if len(fields) > 0 {
		entry, err := r.entities.Update(ctx, entityID, fields)
		if err != nil {
			detail := client.ErrorDetail(err)
			if newEntityID != entityID {
				detail += fmt.Sprintf("\n\nChanging `entity_id` renames %s to %s, and an entity "+
					"cannot move to another domain. To manage another entity instead, or one in "+
					"another domain, replace the resource: `tofu apply -replace=<address>`.",
					entityID, newEntityID)
			}
			resp.Diagnostics.AddError("Updating entity settings", detail)
			// The update is a single command, so nothing changed: keep the prior state rather
			// than the plan.
			resp.State.Raw = req.State.Raw
			return
		}
		plan.computedFrom(entry)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *entitySettingsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state entitySettingsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fields, diags := entitySettingsModel{}.changes(ctx, state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() || len(fields) == 0 {
		return
	}

	// The entity keeps its entity ID: other configuration may refer to it (ADR-0025). It is found by
	// its registry ID, because the entity ID in state is stale after a rename since the last
	// refresh (`-refresh=false`, or in the UI between plan and apply).
	entry, ok, err := r.find(ctx, state)
	if err != nil {
		resp.Diagnostics.AddError("Resetting entity settings", client.ErrorDetail(err))
		return
	}
	if !ok {
		return // An entity that is gone has nothing left to reset.
	}
	entityID := entry.EntityID
	_, err = r.entities.Update(ctx, entityID, fields)
	// An entity that is gone has nothing left to reset. It is gone only if its registry ID is: a
	// rename since the lookup is not.
	current := state
	current.EntityID = types.StringValue(entityID)
	err = client.IgnoreGone(ctx, err, func(ctx context.Context) (bool, error) {
		_, ok, err := r.find(ctx, current)
		return ok, err
	})
	if err != nil {
		resp.Diagnostics.AddError("Resetting entity settings", client.ErrorDetail(err))
	}
}

func (r *entitySettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("entity_id"), req, resp)
}

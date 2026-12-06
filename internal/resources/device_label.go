package resources

import (
	"context"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/toelke/terraform-provider-homeassistant/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*deviceLabelResource)(nil)
	_ resource.ResourceWithImportState = (*deviceLabelResource)(nil)
)

// NewDeviceLabel returns the `homeassistant_device_label` resource.
func NewDeviceLabel() resource.Resource {
	return &deviceLabelResource{}
}

type deviceLabelResource struct {
	devices client.Registry[client.Device]
}

type deviceLabelModel struct {
	DeviceID types.String   `tfsdk:"device_id"`
	LabelID  types.String   `tfsdk:"label_id"`
	Timeouts timeouts.Value `tfsdk:"timeouts"`
}

func (r *deviceLabelResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_device_label"
}

func (r *deviceLabelResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "One label on a device. Unlike `labels` on `homeassistant_device_settings`, it " +
			"leaves the device's other labels alone, so labels set in the UI or by other " +
			"configurations stay. A label removed elsewhere shows as drift and is added " +
			"again. Destroying the resource removes the label, even if the device had it before. Do " +
			"not combine it with `labels` on a `homeassistant_device_settings` of the same device: " +
			"that list removes the label on every apply, and this resource adds it back. Import " +
			"with `<device_id>/<label_id>`.",
		Attributes: map[string]schema.Attribute{
			"device_id": schema.StringAttribute{
				Description: "Device ID, e.g. from the `homeassistant_device` data source. Changing " +
					"it replaces the resource. Create waits for the device to appear in the registry.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"label_id": schema.StringAttribute{
				Description: "ID of the label, e.g. `homeassistant_label.backup.id`. Changing it " +
					"replaces the resource. Since Home Assistant 2026.12, the label must exist.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{Create: true}),
		},
	}
}

func (r *deviceLabelResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	c := haClient(req, resp)
	if c == nil {
		return
	}
	r.devices = client.Devices(c.WS)
}

// editLabels applies edit to the labels of the device that get returns and writes them back if
// that changed them, holding the device's label lock throughout, get included. A device that get
// does not find has nothing to edit.
func (r *deviceLabelResource) editLabels(ctx context.Context, deviceID, label string, get func(context.Context) (client.Device, bool, error), edit func([]string, string) ([]string, bool)) error {
	defer lockLabels("device:" + deviceID)()
	device, ok, err := get(ctx)
	if err != nil || !ok {
		return err
	}
	labels, changed := edit(device.Labels, label)
	if changed {
		_, err = r.devices.Update(ctx, deviceID, map[string]any{"labels": labels})
	}
	return err
}

func (r *deviceLabelResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan deviceLabelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, diags := plan.Timeouts.Create(ctx, defaultSettingsCreateTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	deviceID := plan.DeviceID.ValueString()
	// The wait runs under the lock, so the device it returns is current: no second read.
	await := func(ctx context.Context) (client.Device, bool, error) {
		device, err := awaitDeviceEntry(ctx, r.devices, deviceID, timeout)
		return device, err == nil, err
	}
	if err := r.editLabels(ctx, deviceID, plan.LabelID.ValueString(), await, withLabel); err != nil {
		resp.Diagnostics.AddError("Adding label to device", client.ErrorDetail(err))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *deviceLabelResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state deviceLabelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	device, ok, err := r.devices.Get(ctx, state.DeviceID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Reading device labels", client.ErrorDetail(err))
		return
	}
	// A label removed elsewhere is drift: the next plan adds it again.
	if !ok || !slices.Contains(device.Labels, state.LabelID.ValueString()) {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update changes only `timeouts`: every other attribute forces replacement.
func (r *deviceLabelResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan deviceLabelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *deviceLabelResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state deviceLabelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	deviceID := state.DeviceID.ValueString()
	get := func(ctx context.Context) (client.Device, bool, error) { return r.devices.Get(ctx, deviceID) }
	err := r.editLabels(ctx, deviceID, state.LabelID.ValueString(), get, withoutLabel)
	// A device that is gone has no label left to remove.
	err = client.IgnoreGone(ctx, err, func(ctx context.Context) (bool, error) {
		_, ok, err := get(ctx)
		return ok, err
	})
	if err != nil {
		resp.Diagnostics.AddError("Removing label from device", client.ErrorDetail(err))
	}
}

func (r *deviceLabelResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importLabel(ctx, req, resp, "device_id")
}

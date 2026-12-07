package resources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/toelke/terraform-provider-homeassistant/internal/client"
)

func TestWithLabel(t *testing.T) {
	in := []string{"a", "b"}
	got, changed := withLabel(in, "c")
	if !changed || !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("withLabel(a b, c) = %v, %v", got, changed)
	}
	if got, changed := withLabel(in, "b"); changed || !slices.Equal(got, in) {
		t.Errorf("withLabel(a b, b) = %v, %v; want unchanged", got, changed)
	}
	if got, changed := withLabel(nil, "a"); !changed || !slices.Equal(got, []string{"a"}) {
		t.Errorf("withLabel(nil, a) = %v, %v", got, changed)
	}
	if !slices.Equal(in, []string{"a", "b"}) {
		t.Errorf("input changed to %v", in)
	}
}

func TestWithoutLabel(t *testing.T) {
	in := []string{"a", "b"}
	got, changed := withoutLabel(in, "a")
	if !changed || !slices.Equal(got, []string{"b"}) {
		t.Errorf("withoutLabel(a b, a) = %v, %v", got, changed)
	}
	if got, changed := withoutLabel(in, "c"); changed || !slices.Equal(got, in) {
		t.Errorf("withoutLabel(a b, c) = %v, %v; want unchanged", got, changed)
	}
	// The last label removed must still write a list, not null.
	if got, changed := withoutLabel([]string{"a"}, "a"); !changed || got == nil || len(got) != 0 {
		t.Errorf("withoutLabel(a, a) = %#v, %v; want an empty list", got, changed)
	}
	if !slices.Equal(in, []string{"a", "b"}) {
		t.Errorf("input changed to %v", in)
	}
}

func TestParseLabelImportID(t *testing.T) {
	entry, label, err := parseLabelImportID("light.desk/backup", "entity_id")
	if err != nil || entry != "light.desk" || label != "backup" {
		t.Errorf("parse = %q, %q, %v", entry, label, err)
	}
	for _, id := range []string{"", "light.desk", "light.desk/", "/backup", "a/b/c"} {
		if _, _, err := parseLabelImportID(id, "entity_id"); err == nil {
			t.Errorf("parse(%q): no error", id)
		}
	}
}

// label_id takes label IDs only: before 2026.12, HA stores any string as given, e.g. a name.
func TestLabelIDIsASlug(t *testing.T) {
	for _, r := range []resource.Resource{NewDeviceLabel(), NewEntityLabel()} {
		var resp resource.SchemaResponse
		r.Schema(t.Context(), resource.SchemaRequest{}, &resp)
		labelID := resp.Schema.Attributes["label_id"].(schema.StringAttribute)
		for in, valid := range map[string]bool{"energy_report": true, "backup_2": true, "Energy report": false, "": false} {
			vresp := &validator.StringResponse{}
			for _, v := range labelID.Validators {
				v.ValidateString(t.Context(), validator.StringRequest{Path: path.Root("label_id"), ConfigValue: types.StringValue(in)}, vresp)
			}
			if got := !vresp.Diagnostics.HasError(); got != valid {
				t.Errorf("%T: label_id %q: valid = %v, want %v", r, in, got, valid)
			}
		}
	}
}

// fakeDeviceRegistry is a WSCommander over devices that is safe for concurrent use. Each `list`
// pauses after taking its snapshot, so label resources that do not lock would drop each other's
// labels.
type fakeDeviceRegistry struct {
	mu      sync.Mutex
	devices map[string]client.Device
	updates int
}

func (f *fakeDeviceRegistry) Command(_ context.Context, typ string, params map[string]any, result any) error {
	f.mu.Lock()
	var reply any
	switch typ {
	case "config/device_registry/list":
		reply = slices.Collect(maps.Values(f.devices))
	case "config/device_registry/update":
		f.updates++
		d, ok := f.devices[params["device_id"].(string)]
		if !ok {
			f.mu.Unlock()
			return &client.WSError{Code: "not_found", Message: "Device not found"}
		}
		d.Labels = params["labels"].([]string)
		f.devices[d.ID] = d
		reply = d
	default:
		f.mu.Unlock()
		return &client.WSError{Code: "unknown_command", Message: typ}
	}
	b, _ := json.Marshal(reply)
	f.mu.Unlock()
	if typ == "config/device_registry/list" {
		time.Sleep(time.Millisecond)
	}
	return json.Unmarshal(b, result)
}

func (f *fakeDeviceRegistry) labels(id string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.devices[id].Labels
}

// nullTimeouts is an unset `timeouts` block with the given timeouts.
func nullTimeouts(names ...string) timeouts.Value {
	attrTypes := map[string]attr.Type{}
	for _, n := range names {
		attrTypes[n] = types.StringType
	}
	return timeouts.Value{Object: types.ObjectNull(attrTypes)}
}

// withTimeout returns the `timeouts` block v with the timeout name set to value.
func withTimeout(v timeouts.Value, name, value string) timeouts.Value {
	attrTypes := v.AttributeTypes(context.Background())
	attrs := make(map[string]attr.Value, len(attrTypes))
	for n := range attrTypes {
		attrs[n] = types.StringNull()
	}
	maps.Copy(attrs, v.Attributes())
	attrs[name] = types.StringValue(value)
	return timeouts.Value{Object: types.ObjectValueMust(attrTypes, attrs)}
}

func deviceLabel(deviceID, labelID string) deviceLabelModel {
	return deviceLabelModel{DeviceID: types.StringValue(deviceID), LabelID: types.StringValue(labelID), Timeouts: nullTimeouts("create")}
}

// modelOf returns the model in s; ok is false if s is null, i.e. the resource was removed.
func modelOf[M any](t *testing.T, s tfsdk.State) (m M, ok bool) {
	t.Helper()
	if s.Raw.IsNull() {
		return m, false
	}
	if diags := s.Get(t.Context(), &m); diags.HasError() {
		t.Fatal(diags)
	}
	return m, true
}

// nullStateOf is the state the framework starts a Create from: null, with planned's schema.
func nullStateOf(planned tfsdk.State) tfsdk.State {
	return tfsdk.State{Schema: planned.Schema, Raw: tftypes.NewValue(planned.Raw.Type(), nil)}
}

// createWith runs r's Create on plan and returns the new state and the diagnostics. Like the
// framework, it starts the new state from null, which a Create without an error must replace.
func createWith[M any](t *testing.T, r resource.Resource, plan M) (M, diag.Diagnostics) {
	t.Helper()
	planned := stateOf(t, r, plan)
	resp := resource.CreateResponse{State: nullStateOf(planned)}
	r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan(planned)}, &resp)
	got, ok := modelOf[M](t, resp.State)
	if !ok && !resp.Diagnostics.HasError() {
		t.Error("Create succeeded without setting the state")
	}
	return got, resp.Diagnostics
}

// readWith runs r's Read on state, which must not fail, and returns the new state; ok is false if
// Read removed the resource.
func readWith[M any](t *testing.T, r resource.Resource, state M) (M, bool) {
	t.Helper()
	s := stateOf(t, r, state)
	resp := resource.ReadResponse{State: s}
	r.Read(t.Context(), resource.ReadRequest{State: s}, &resp)
	checkDiags(t, resp.Diagnostics, "")
	return modelOf[M](t, resp.State)
}

// updateWith runs r's Update from state to plan and returns the new state and the diagnostics.
// Like the framework, it starts the new state from the prior state.
func updateWith[M any](t *testing.T, r resource.Resource, state, plan M) (M, diag.Diagnostics) {
	t.Helper()
	prior := stateOf(t, r, state)
	resp := resource.UpdateResponse{State: prior}
	r.Update(t.Context(), resource.UpdateRequest{State: prior, Plan: tfsdk.Plan(stateOf(t, r, plan))}, &resp)
	got, _ := modelOf[M](t, resp.State)
	return got, resp.Diagnostics
}

// deleteWith runs r's Delete on state and returns the diagnostics.
func deleteWith[M any](t *testing.T, r resource.Resource, state M) diag.Diagnostics {
	t.Helper()
	resp := resource.DeleteResponse{}
	r.Delete(t.Context(), resource.DeleteRequest{State: stateOf(t, r, state)}, &resp)
	return resp.Diagnostics
}

func TestDeviceLabelCreateKeepsOtherLabels(t *testing.T) {
	f := &fakeDeviceRegistry{devices: map[string]client.Device{"moon1": {ID: "moon1", Labels: []string{"mine"}}}}
	r := &deviceLabelResource{devices: client.Devices(f)}
	_, diags := createWith(t, r, deviceLabel("moon1", "backup"))
	checkDiags(t, diags, "")
	if got := f.labels("moon1"); !slices.Equal(got, []string{"mine", "backup"}) {
		t.Errorf("labels = %v, want mine and backup", got)
	}
	// A label the device already has is not written again.
	_, diags = createWith(t, r, deviceLabel("moon1", "mine"))
	checkDiags(t, diags, "")
	if f.updates != 1 {
		t.Errorf("updates = %d, want 1", f.updates)
	}
}

// Label resources on one device that Tofu applies in parallel keep each other's labels.
func TestDeviceLabelCreateInParallel(t *testing.T) {
	f := &fakeDeviceRegistry{devices: map[string]client.Device{"moon1": {ID: "moon1", Labels: []string{"mine"}}}}
	r := &deviceLabelResource{devices: client.Devices(f)}
	want := []string{"mine"}
	// The plans are built here: t.Fatal may only run on the test's goroutine.
	var plans []tfsdk.State
	for i := range 8 {
		label := fmt.Sprintf("l%d", i)
		want = append(want, label)
		plans = append(plans, stateOf(t, r, deviceLabel("moon1", label)))
	}
	var wg sync.WaitGroup
	for _, planned := range plans {
		wg.Go(func() {
			resp := resource.CreateResponse{State: nullStateOf(planned)}
			r.Create(context.Background(), resource.CreateRequest{Plan: tfsdk.Plan(planned)}, &resp)
			if resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
				t.Errorf("Create: state %v, %v", resp.State.Raw, resp.Diagnostics)
			}
		})
	}
	wg.Wait()
	got := slices.Sorted(slices.Values(f.labels("moon1")))
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("labels = %v, want %v", got, want)
	}
}

// Create waits for the device without holding the device's label lock, so label resources that
// wait for one device do not queue for it, each for its own timeout.
func TestDeviceLabelCreateWaitsOutsideTheLock(t *testing.T) {
	fastPolls(t)
	r := &deviceLabelResource{devices: client.Devices(&fakeDeviceRegistry{devices: map[string]client.Device{}})}
	plan := deviceLabel("late", "backup")
	plan.Timeouts = withTimeout(plan.Timeouts, "create", "20ms")
	planned := stateOf(t, r, plan)
	unlock := lockLabels("device:late")
	done := make(chan diag.Diagnostics, 1)
	go func() {
		resp := resource.CreateResponse{State: nullStateOf(planned)}
		r.Create(context.Background(), resource.CreateRequest{Plan: tfsdk.Plan(planned)}, &resp)
		done <- resp.Diagnostics
	}()
	select {
	case diags := <-done:
		unlock()
		checkDiags(t, diags, "did not appear")
	case <-time.After(10 * time.Second):
		unlock()
		<-done
		t.Fatal("Create waited for the device's label lock before it waited for the device")
	}
}

func TestDeviceLabelRead(t *testing.T) {
	r := &deviceLabelResource{devices: client.Devices(&fakeDeviceRegistry{devices: map[string]client.Device{
		"moon1": {ID: "moon1", Labels: []string{"mine", "backup"}},
	}})}
	if _, ok := readWith(t, r, deviceLabel("moon1", "backup")); !ok {
		t.Error("Read removed a label that is there")
	}
	if _, ok := readWith(t, r, deviceLabel("moon1", "other")); ok {
		t.Error("Read kept a label that is gone")
	}
	if _, ok := readWith(t, r, deviceLabel("gone", "backup")); ok {
		t.Error("Read kept a device that is gone")
	}
}

func TestDeviceLabelDelete(t *testing.T) {
	f := &fakeDeviceRegistry{devices: map[string]client.Device{"moon1": {ID: "moon1", Labels: []string{"mine", "backup"}}}}
	r := &deviceLabelResource{devices: client.Devices(f)}
	checkDiags(t, deleteWith(t, r, deviceLabel("moon1", "backup")), "")
	if got := f.labels("moon1"); !slices.Equal(got, []string{"mine"}) {
		t.Errorf("labels = %v, want only mine", got)
	}
	// Removed elsewhere already, or the device is gone: nothing to do.
	checkDiags(t, deleteWith(t, r, deviceLabel("moon1", "backup")), "")
	checkDiags(t, deleteWith(t, r, deviceLabel("gone", "backup")), "")
	if f.updates != 1 {
		t.Errorf("updates = %d, want 1", f.updates)
	}
}

func entityLabel(id, entityID, labelID string) entityLabelModel {
	return entityLabelModel{
		ID: types.StringValue(id), EntityID: types.StringValue(entityID),
		LabelID: types.StringValue(labelID), Timeouts: nullTimeouts("create", "update"),
	}
}

func TestEntityLabelCreate(t *testing.T) {
	f := &fakeEntityRegistry{entries: map[string]client.EntityEntry{
		"sensor.moon": {ID: "abc", EntityID: "sensor.moon", Labels: []string{"mine"}},
	}}
	r := &entityLabelResource{entities: client.Entities(f)}
	plan := entityLabel("", "sensor.moon", "backup")
	plan.ID = types.StringUnknown()
	got, diags := createWith(t, r, plan)
	checkDiags(t, diags, "")
	if got.ID.ValueString() != "abc" {
		t.Errorf("id = %v, want abc", got.ID)
	}
	if labels := f.entries["sensor.moon"].Labels; !slices.Equal(labels, []string{"mine", "backup"}) {
		t.Errorf("labels = %v, want mine and backup", labels)
	}
}

// readEntityLabel runs the entity label's read on state with the private state private. The read
// must not fail. It returns the new state; ok is false if Read would remove the resource.
func readEntityLabel(t *testing.T, f *fakeEntityRegistry, state entityLabelModel, private fakePrivate) (entityLabelModel, bool) {
	t.Helper()
	var diags diag.Diagnostics
	ok := (&entityLabelResource{entities: client.Entities(f)}).read(t.Context(), &state, private, private, &diags)
	checkDiags(t, diags, "")
	return state, ok
}

func TestEntityLabelRead(t *testing.T) {
	registry := func() *fakeEntityRegistry {
		return &fakeEntityRegistry{entries: map[string]client.EntityEntry{
			"sensor.renamed": {ID: "abc", EntityID: "sensor.renamed", Labels: []string{"backup"}},
		}}
	}
	tests := []struct {
		name               string
		state              entityLabelModel
		wantOK             bool
		wantID, wantEntity string
	}{
		{"unchanged", entityLabel("abc", "sensor.renamed", "backup"), true, "abc", "sensor.renamed"},
		// entity_id only selects the entity: a rename made elsewhere does not show as drift.
		{"renamed elsewhere", entityLabel("abc", "sensor.old", "backup"), true, "abc", "sensor.old"},
		{"imported: no id yet", entityLabel("", "sensor.renamed", "backup"), true, "abc", "sensor.renamed"},
		// The resource stays; Read flags the label as missing, see TestEntityLabelRestoredAfterRename.
		{"label removed elsewhere", entityLabel("abc", "sensor.renamed", "other"), true, "abc", "sensor.renamed"},
		{"imported: label missing", entityLabel("", "sensor.renamed", "other"), false, "", ""},
		{"entity gone", entityLabel("xyz", "sensor.old", "backup"), false, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.state.ID.ValueString() == "" {
				tt.state.ID = types.StringNull()
			}
			got, ok := readEntityLabel(t, registry(), tt.state, fakePrivate{})
			if ok != tt.wantOK || (ok && (got.ID.ValueString() != tt.wantID || got.EntityID.ValueString() != tt.wantEntity)) {
				t.Errorf("Read = %v, %v / %v; want ok %v, id %q, entity_id %q", ok, got.ID, got.EntityID, tt.wantOK, tt.wantID, tt.wantEntity)
			}
		})
	}
}

// After a rename made elsewhere, Read lists the registry once, and from then on looks for the
// entity under its new entity ID.
func TestEntityLabelReadRemembersRename(t *testing.T) {
	f := &fakeEntityRegistry{entries: map[string]client.EntityEntry{
		"sensor.renamed": {ID: "abc", EntityID: "sensor.renamed", Labels: []string{"backup"}},
		"sensor.other":   {ID: "def", EntityID: "sensor.other", Labels: []string{"backup"}},
	}}
	private := fakePrivate{}
	for i, want := range [][]string{{"get", "list"}, {"get"}} {
		f.calls = nil
		got, ok := readEntityLabel(t, f, entityLabel("abc", "sensor.old", "backup"), private)
		if !ok || got.EntityID.ValueString() != "sensor.old" {
			t.Fatalf("read %d = %v / %v, %v; want the label kept, entity_id sensor.old", i, got.ID, got.EntityID, ok)
		}
		if !slices.Equal(f.calls, want) {
			t.Errorf("read %d: calls = %q, want %q", i, f.calls, want)
		}
	}
	// Where private says another registry ID was seen, e.g. before the label moved, does not count.
	f.calls = nil
	if _, ok := readEntityLabel(t, f, entityLabel("def", "sensor.other", "backup"), private); !ok || !slices.Equal(f.calls, []string{"get"}) {
		t.Errorf("read of another entity = %v, calls %q; want the label kept after one get", ok, f.calls)
	}
}

// A label removed elsewhere after a rename made elsewhere: Read keeps the resource and flags the
// label as missing, and Update adds it again to the entity found by its registry ID, without
// waiting for the stale entity ID, whether the config still has it or follows the rename.
func TestEntityLabelRestoredAfterRename(t *testing.T) {
	for _, planned := range []string{"sensor.old", "sensor.renamed"} {
		t.Run(planned, func(t *testing.T) {
			f := &fakeEntityRegistry{entries: map[string]client.EntityEntry{
				"sensor.renamed": {ID: "abc", EntityID: "sensor.renamed", Labels: []string{"mine"}},
			}}
			private := fakePrivate{}
			state, ok := readEntityLabel(t, f, entityLabel("abc", "sensor.old", "backup"), private)
			if !ok || state.EntityID.ValueString() != "sensor.old" {
				t.Fatalf("Read = %v / %v, %v; want the resource kept with entity_id sensor.old", state.ID, state.EntityID, ok)
			}
			var diags diag.Diagnostics
			if !labelMissing(t.Context(), private, "abc", &diags) || labelMissing(t.Context(), private, "def", &diags) {
				t.Error("labelMissing: want true for abc only")
			}
			checkDiags(t, diags, "")

			state.Timeouts = withTimeout(state.Timeouts, "update", "1ms")
			plan := state
			plan.ID, plan.EntityID = types.StringUnknown(), types.StringValue(planned)
			got, diags := updateWith(t, &entityLabelResource{entities: client.Entities(f)}, state, plan)
			checkDiags(t, diags, "")
			if got.ID.ValueString() != "abc" || got.EntityID.ValueString() != planned {
				t.Errorf("state = %v / %v, want abc / %s", got.ID, got.EntityID, planned)
			}
			if labels := f.entries["sensor.renamed"].Labels; !slices.Equal(labels, []string{"mine", "backup"}) {
				t.Errorf("labels = %v, want mine and backup", labels)
			}
			// Read again: the label is there, so nothing is flagged any more.
			if _, ok := readEntityLabel(t, f, got, private); !ok || labelMissing(t.Context(), private, "abc", &diags) {
				t.Errorf("Read after Update = %v, still flagged %v", ok, labelMissing(t.Context(), private, "abc", &diags))
			}
		})
	}
}

// After a rename, Delete removes the label from the entity found by its registry ID.
func TestEntityLabelDeleteAfterRename(t *testing.T) {
	f := &fakeEntityRegistry{entries: map[string]client.EntityEntry{
		"sensor.renamed": {ID: "abc", EntityID: "sensor.renamed", Labels: []string{"mine", "backup"}},
	}}
	r := &entityLabelResource{entities: client.Entities(f)}
	checkDiags(t, deleteWith(t, r, entityLabel("abc", "sensor.old", "backup")), "")
	if got := f.updateParams["entity_id"]; got != "sensor.renamed" {
		t.Errorf("update entity_id = %v, want sensor.renamed", got)
	}
	if labels := f.entries["sensor.renamed"].Labels; !slices.Equal(labels, []string{"mine"}) {
		t.Errorf("labels = %v, want only mine", labels)
	}
	// The entity is gone: nothing to do.
	checkDiags(t, deleteWith(t, r, entityLabel("xyz", "sensor.gone", "backup")), "")
}

// The config follows a rename made elsewhere: only the state changes.
func TestEntityLabelUpdateSameEntity(t *testing.T) {
	f := &fakeEntityRegistry{entries: map[string]client.EntityEntry{
		"sensor.renamed": {ID: "abc", EntityID: "sensor.renamed", Labels: []string{"backup"}},
	}}
	plan := entityLabel("", "sensor.renamed", "backup")
	plan.ID = types.StringUnknown()
	got, diags := updateWith(t, &entityLabelResource{entities: client.Entities(f)}, entityLabel("abc", "sensor.old", "backup"), plan)
	checkDiags(t, diags, "")
	if got.ID.ValueString() != "abc" || got.EntityID.ValueString() != "sensor.renamed" {
		t.Errorf("state = %v / %v, want abc / sensor.renamed", got.ID, got.EntityID)
	}
	if slices.Contains(f.calls, "update") {
		t.Errorf("calls = %q, want no update", f.calls)
	}
}

func TestEntityLabelUpdateMovesLabel(t *testing.T) {
	for _, oldGone := range []bool{false, true} {
		t.Run(fmt.Sprintf("old entity gone: %v", oldGone), func(t *testing.T) {
			f := &fakeEntityRegistry{entries: map[string]client.EntityEntry{
				"sensor.new": {ID: "def", EntityID: "sensor.new", Labels: []string{"theirs"}},
			}}
			if !oldGone {
				f.entries["sensor.old"] = client.EntityEntry{ID: "abc", EntityID: "sensor.old", Labels: []string{"mine", "backup"}}
			}
			plan := entityLabel("", "sensor.new", "backup")
			plan.ID = types.StringUnknown()
			got, diags := updateWith(t, &entityLabelResource{entities: client.Entities(f)}, entityLabel("abc", "sensor.old", "backup"), plan)
			checkDiags(t, diags, "")
			if got.ID.ValueString() != "def" || got.EntityID.ValueString() != "sensor.new" {
				t.Errorf("state = %v / %v, want def / sensor.new", got.ID, got.EntityID)
			}
			if labels := f.entries["sensor.new"].Labels; !slices.Equal(labels, []string{"theirs", "backup"}) {
				t.Errorf("new entity's labels = %v, want theirs and backup", labels)
			}
			if labels := f.entries["sensor.old"].Labels; !oldGone && !slices.Equal(labels, []string{"mine"}) {
				t.Errorf("old entity's labels = %v, want only mine", labels)
			}
		})
	}
}

// Update waits for the new entity ID for `timeouts.update`, and the error says so.
func TestEntityLabelUpdateTimesOut(t *testing.T) {
	fastPolls(t)
	f := &fakeEntityRegistry{entries: map[string]client.EntityEntry{
		"sensor.old": {ID: "abc", EntityID: "sensor.old", Labels: []string{"backup"}},
	}}
	state := entityLabel("abc", "sensor.old", "backup")
	state.Timeouts = withTimeout(withTimeout(state.Timeouts, "create", "1h"), "update", "20ms")
	plan := state
	plan.ID, plan.EntityID = types.StringUnknown(), types.StringValue("sensor.typo")
	got, diags := updateWith(t, &entityLabelResource{entities: client.Entities(f)}, state, plan)
	checkDiags(t, diags, "raise `timeouts.update`")
	if got.EntityID.ValueString() != "sensor.old" {
		t.Errorf("entity_id = %v, want sensor.old kept", got.EntityID)
	}
}

// If a move cannot remove the label from the old entity, the state keeps the old entity, and the
// label comes off the new one again, unless it was there before.
func TestEntityLabelUpdateFailedRemoval(t *testing.T) {
	for _, hadLabel := range []bool{false, true} {
		t.Run(fmt.Sprintf("new entity had the label: %v", hadLabel), func(t *testing.T) {
			before := []string{"theirs"}
			if hadLabel {
				before = append(before, "backup")
			}
			f := &fakeEntityRegistry{
				entries: map[string]client.EntityEntry{
					"sensor.old": {ID: "abc", EntityID: "sensor.old", Labels: []string{"mine", "backup"}},
					"sensor.new": {ID: "def", EntityID: "sensor.new", Labels: before},
				},
				failUpdates: map[string]error{"sensor.old": errors.New("connection lost")},
			}
			plan := entityLabel("", "sensor.new", "backup")
			plan.ID = types.StringUnknown()
			got, diags := updateWith(t, &entityLabelResource{entities: client.Entities(f)}, entityLabel("abc", "sensor.old", "backup"), plan)
			checkDiags(t, diags, "connection lost")
			if got.ID.ValueString() != "abc" || got.EntityID.ValueString() != "sensor.old" {
				t.Errorf("state = %v / %v, want abc / sensor.old kept", got.ID, got.EntityID)
			}
			if labels := f.entries["sensor.new"].Labels; !slices.Equal(labels, before) {
				t.Errorf("new entity's labels = %v, want %v as before", labels, before)
			}
		})
	}
}

// If a move's write to the new entity fails after it was applied, e.g. its reply is lost, the
// label comes off the new entity again and the state keeps the old entity. A label the new entity
// had before is never written, so it cannot be taken off.
func TestEntityLabelUpdateFailedAdd(t *testing.T) {
	f := &fakeEntityRegistry{
		entries: map[string]client.EntityEntry{
			"sensor.old": {ID: "abc", EntityID: "sensor.old", Labels: []string{"mine", "backup"}},
			"sensor.new": {ID: "def", EntityID: "sensor.new", Labels: []string{"theirs"}},
		},
		failAfterUpdates: map[string]error{"sensor.new": errors.New("connection lost")},
	}
	plan := entityLabel("", "sensor.new", "backup")
	plan.ID = types.StringUnknown()
	got, diags := updateWith(t, &entityLabelResource{entities: client.Entities(f)}, entityLabel("abc", "sensor.old", "backup"), plan)
	checkDiags(t, diags, "connection lost")
	if got.ID.ValueString() != "abc" || got.EntityID.ValueString() != "sensor.old" {
		t.Errorf("state = %v / %v, want abc / sensor.old kept", got.ID, got.EntityID)
	}
	if labels := f.entries["sensor.new"].Labels; !slices.Equal(labels, []string{"theirs"}) {
		t.Errorf("new entity's labels = %v, want only theirs", labels)
	}
	if labels := f.entries["sensor.old"].Labels; !slices.Equal(labels, []string{"mine", "backup"}) {
		t.Errorf("old entity's labels = %v, want mine and backup kept", labels)
	}
}

// After Update puts back a label that Read found missing, private state no longer flags it, so a
// plan without refresh plans no update.
func TestEntityLabelClearLabelMissing(t *testing.T) {
	private := fakePrivate{}
	value, _ := json.Marshal(lastSeen{ID: "abc", EntityID: "sensor.renamed", LabelMissing: true})
	private[lastSeenKey] = value
	var diags diag.Diagnostics
	clearLabelMissing(t.Context(), private, private, "def", &diags)
	if !labelMissing(t.Context(), private, "abc", &diags) {
		t.Error("another registry ID cleared the flag")
	}
	clearLabelMissing(t.Context(), private, private, "abc", &diags)
	checkDiags(t, diags, "")
	seen, known, _ := readLastSeen(t.Context(), private, "abc")
	if !known || seen.LabelMissing || seen.EntityID != "sensor.renamed" {
		t.Errorf("last seen = %+v, %v; want sensor.renamed without the flag", seen, known)
	}
}

// An entity renamed elsewhere between the lookup and the write gets its label all the same.
func TestEntityLabelRenamedDuringWrite(t *testing.T) {
	f := &fakeEntityRegistry{entries: map[string]client.EntityEntry{
		"sensor.old": {ID: "abc", EntityID: "sensor.old", Labels: []string{"mine"}},
	}}
	f.beforeUpdate = func() {
		e := f.entries["sensor.old"]
		delete(f.entries, "sensor.old")
		e.EntityID = "sensor.renamed"
		f.entries["sensor.renamed"] = e
	}
	r := &entityLabelResource{entities: client.Entities(f)}
	found, _, err := r.editLabels(t.Context(), entityLabel("abc", "sensor.old", "backup"), withLabel)
	if err != nil || !found {
		t.Fatalf("editLabels = %v, %v", found, err)
	}
	if labels := f.entries["sensor.renamed"].Labels; !slices.Equal(labels, []string{"mine", "backup"}) {
		t.Errorf("labels = %v, want mine and backup on the renamed entity", labels)
	}
}

func TestEntityLabelModifyPlan(t *testing.T) {
	r := &entityLabelResource{}
	state := stateOf(t, r, entityLabel("abc", "sensor.old", "backup"))
	for _, tt := range []struct {
		entityID    string
		wantUnknown bool
	}{
		{"sensor.old", false},
		{"sensor.new", true},
	} {
		planned := stateOf(t, r, entityLabel("abc", tt.entityID, "backup"))
		resp := resource.ModifyPlanResponse{Plan: tfsdk.Plan(planned)}
		r.ModifyPlan(t.Context(), resource.ModifyPlanRequest{State: state, Plan: tfsdk.Plan(planned)}, &resp)
		checkDiags(t, resp.Diagnostics, "")
		var id types.String
		resp.Plan.GetAttribute(t.Context(), path.Root("id"), &id)
		if id.IsUnknown() != tt.wantUnknown {
			t.Errorf("entity_id %s: id = %v, want unknown %v", tt.entityID, id, tt.wantUnknown)
		}
	}
}

package resources

import (
	"context"
	"encoding/json"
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
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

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

// createWith runs r's Create on plan and returns the new state and the diagnostics.
func createWith[M any](t *testing.T, r resource.Resource, plan M) (M, diag.Diagnostics) {
	t.Helper()
	planned := stateOf(t, r, plan)
	resp := resource.CreateResponse{State: planned}
	r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan(planned)}, &resp)
	got, _ := modelOf[M](t, resp.State)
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
// Like the framework, it starts the new state from the plan.
func updateWith[M any](t *testing.T, r resource.Resource, state, plan M) (M, diag.Diagnostics) {
	t.Helper()
	planned := stateOf(t, r, plan)
	resp := resource.UpdateResponse{State: planned}
	r.Update(t.Context(), resource.UpdateRequest{State: stateOf(t, r, state), Plan: tfsdk.Plan(planned)}, &resp)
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
			resp := resource.CreateResponse{State: planned}
			r.Create(context.Background(), resource.CreateRequest{Plan: tfsdk.Plan(planned)}, &resp)
			if resp.Diagnostics.HasError() {
				t.Errorf("Create: %v", resp.Diagnostics)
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
		// entity_id only selects the entity on create: a rename is not drift.
		{"renamed elsewhere", entityLabel("abc", "sensor.old", "backup"), true, "abc", "sensor.old"},
		{"imported: no id yet", entityLabel("", "sensor.renamed", "backup"), true, "abc", "sensor.renamed"},
		{"label removed elsewhere", entityLabel("abc", "sensor.renamed", "other"), false, "", ""},
		{"entity gone", entityLabel("xyz", "sensor.old", "backup"), false, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.state.ID.ValueString() == "" {
				tt.state.ID = types.StringNull()
			}
			got, ok := readWith(t, &entityLabelResource{entities: client.Entities(registry())}, tt.state)
			if ok != tt.wantOK || (ok && (got.ID.ValueString() != tt.wantID || got.EntityID.ValueString() != tt.wantEntity)) {
				t.Errorf("Read = %v, %v / %v; want ok %v, id %q, entity_id %q", ok, got.ID, got.EntityID, tt.wantOK, tt.wantID, tt.wantEntity)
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
	found, err := r.editLabels(t.Context(), entityLabel("abc", "sensor.old", "backup"), withLabel)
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

package resources

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Helpers shared by the label resources. Home Assistant has no command that adds or
// removes one label: the registries' `update` takes the complete list. So a label resource reads
// the entry, edits its list, and writes it back.

// labelIDSeparator separates the entry and the label ID in the import ID of a label resource.
// Label IDs are slugs, so they never contain it.
const labelIDSeparator = "/"

// labelLocks holds one mutex per registry entry. A label resource holds its entry's mutex from
// reading the labels to writing them back, so label resources on one entry that Tofu applies in
// parallel do not drop each other's label. It serializes only within this provider instance.
var labelLocks sync.Map

// lockLabels locks the labels of the registry entry key, e.g. `device:<device_id>`, and returns
// the function that unlocks them.
func lockLabels(key string) (unlock func()) {
	m, _ := labelLocks.LoadOrStore(key, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// withLabel returns labels with label added, and whether that changed anything.
func withLabel(labels []string, label string) ([]string, bool) {
	if slices.Contains(labels, label) {
		return labels, false
	}
	return append(slices.Clone(labels), label), true
}

// withoutLabel returns labels without label, and whether that changed anything.
func withoutLabel(labels []string, label string) ([]string, bool) {
	if !slices.Contains(labels, label) {
		return labels, false
	}
	return slices.DeleteFunc(slices.Clone(labels), func(l string) bool { return l == label }), true
}

// importLabel sets the attribute entryAttr (e.g. `device_id`) and `label_id` of an imported label
// resource from the import ID `<entry>/<label_id>`.
func importLabel(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse, entryAttr string) {
	entry, label, err := parseLabelImportID(req.ID, entryAttr)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(entryAttr), entry)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("label_id"), label)...)
}

// parseLabelImportID splits the import ID `<entry>/<label_id>` of a label resource, where entry
// is what names the registry entry (entryName, e.g. `device_id`).
func parseLabelImportID(id, entryName string) (entry, label string, err error) {
	entry, label, ok := strings.Cut(id, labelIDSeparator)
	if !ok || entry == "" || label == "" || strings.Contains(label, labelIDSeparator) {
		return "", "", fmt.Errorf("expected `<%s>%s<label_id>`, got %q", entryName, labelIDSeparator, id)
	}
	return entry, label, nil
}

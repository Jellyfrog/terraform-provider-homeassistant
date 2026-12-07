package resources_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/toelke/terraform-provider-homeassistant/internal/acctest"
	"github.com/toelke/terraform-provider-homeassistant/internal/client"
)

// deviceLabelConfig adds the label Acc Backup, or with archive Acc Archive in its place, and, with
// watch, Acc Watch to the device.
func deviceLabelConfig(deviceID string, archive, watch bool) string {
	label := "backup"
	if archive {
		label = "archive"
	}
	config := acctest.ProviderConfig + fmt.Sprintf(`
resource "homeassistant_label" "backup" {
  name = "Acc Backup"
}

resource "homeassistant_label" "archive" {
  name = "Acc Archive"
}

resource "homeassistant_label" "watch" {
  name = "Acc Watch"
}

resource "homeassistant_device_label" "backup" {
  device_id = %q
  label_id  = homeassistant_label.%s.id
}
`, deviceID, label)
	if watch {
		config += fmt.Sprintf(`
resource "homeassistant_device_label" "watch" {
  device_id = %q
  label_id  = homeassistant_label.watch.id
}
`, deviceID)
	}
	return config
}

// captureID is a check that stores the `id` of the resource addr in v.
func captureID(addr string, v *string) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith(addr, "id", func(value string) error {
		*v = value
		if value == "" {
			return fmt.Errorf("%s.id is empty", addr)
		}
		return nil
	})
}

// checkLabels checks that labels holds every label in has and none in hasNot. They are pointers
// because the tests learn label IDs from state while they run.
func checkLabels(labels []string, has, hasNot []*string) error {
	for _, l := range has {
		if !slices.Contains(labels, *l) {
			return fmt.Errorf("labels = %v, want %s on it", labels, *l)
		}
	}
	for _, l := range hasNot {
		if slices.Contains(labels, *l) {
			return fmt.Errorf("labels = %v, want %s gone", labels, *l)
		}
	}
	return nil
}

func TestAccDeviceLabel(t *testing.T) {
	const backup, watch = "homeassistant_device_label.backup", "homeassistant_device_label.watch"
	deviceID := moonDevice(t)
	// Labels set in the UI, before and while the configuration manages the device's labels.
	mine := createLabel(t, "Acc Mine")
	other := createLabel(t, "Acc Other")
	devices := client.Devices(haClient(t).WS)
	setLabels := func(labels ...string) {
		if _, err := devices.Update(context.Background(), deviceID, map[string]any{"labels": labels}); err != nil {
			t.Fatal(err)
		}
	}
	// The IDs HA gave the labels of the configuration, read from state in the first step.
	var backupID, archiveID, watchID string
	deviceLabels := func(has, hasNot []*string) resource.TestCheckFunc {
		return checkDevice(t, deviceID, func(d client.Device) error { return checkLabels(d.Labels, has, hasNot) })
	}
	setLabels(mine.LabelID)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		// Destroy leaves the labels set in the UI. Destroying a label removes it from the device
		// anyway, so whether the label resource removed its own does not show here.
		CheckDestroy: deviceLabels([]*string{&mine.LabelID, &other.LabelID}, nil),
		Steps: []resource.TestStep{
			{
				// Both labels are added in parallel, and the one set in the UI stays.
				Config: deviceLabelConfig(deviceID, false, true),
				Check: resource.ComposeTestCheckFunc(
					captureID("homeassistant_label.backup", &backupID),
					captureID("homeassistant_label.archive", &archiveID),
					captureID("homeassistant_label.watch", &watchID),
					deviceLabels([]*string{&mine.LabelID, &backupID, &watchID}, []*string{&archiveID}),
				),
			},
			{
				// A label removed in the UI is drift: the plan adds it again.
				PreConfig: func() { setLabels(mine.LabelID, watchID) },
				Config:    deviceLabelConfig(deviceID, false, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(backup, plancheck.ResourceActionCreate)},
				},
				Check: deviceLabels([]*string{&mine.LabelID, &backupID, &watchID}, nil),
			},
			{
				// A label added in the UI causes no diff.
				PreConfig: func() { setLabels(mine.LabelID, backupID, watchID, other.LabelID) },
				Config:    deviceLabelConfig(deviceID, false, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:                         backup,
				ImportState:                          true,
				ImportStateIdFunc:                    func(*terraform.State) (string, error) { return deviceID + "/" + backupID, nil },
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "label_id",
			},
			{
				// Another label replaces the resource: its old label goes, and the others stay.
				Config: deviceLabelConfig(deviceID, true, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(backup, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: deviceLabels([]*string{&mine.LabelID, &archiveID, &watchID, &other.LabelID}, []*string{&backupID}),
			},
			{
				// Destroying one label resource removes its label and no other.
				Config: deviceLabelConfig(deviceID, true, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(watch, plancheck.ResourceActionDestroy)},
				},
				Check: deviceLabels([]*string{&mine.LabelID, &archiveID, &other.LabelID}, []*string{&watchID}),
			},
		},
	})
}

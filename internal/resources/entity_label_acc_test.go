package resources_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/toelke/terraform-provider-homeassistant/internal/acctest"
	"github.com/toelke/terraform-provider-homeassistant/internal/client"
)

// entityLabelConfig adds the label Acc Backup to the entity, or, with entityID empty, only creates
// the label.
func entityLabelConfig(entityID string) string {
	config := acctest.ProviderConfig + `
resource "homeassistant_label" "backup" {
  name = "Acc Backup"
}
`
	if entityID != "" {
		config += fmt.Sprintf(`
resource "homeassistant_entity_label" "backup" {
  entity_id = %q
  label_id  = homeassistant_label.backup.id
}
`, entityID)
	}
	return config
}

func TestAccEntityLabel(t *testing.T) {
	const addr = "homeassistant_entity_label.backup"
	entityID := moonEntity(t)
	renamed := "sensor.acc_moon_labelled"
	other := templateSensor(t, "Acc Labelled")
	mine := createLabel(t, "Acc Mine")
	if _, err := client.Entities(haClient(t).WS).Update(t.Context(), entityID, map[string]any{"labels": []string{mine.LabelID}}); err != nil {
		t.Fatal(err)
	}
	// The registry ID of the moon entity and the ID HA gave the label, read from state in the
	// first step.
	var registryID, backupID string
	entityLabels := func(entityID string, has, hasNot []*string) resource.TestCheckFunc {
		return checkEntityEntry(t, entityID, func(e client.EntityEntry) error { return checkLabels(e.Labels, has, hasNot) })
	}
	both := []*string{&mine.LabelID, &backupID}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             entityLabels(renamed, []*string{&mine.LabelID}, []*string{&backupID}),
		Steps: []resource.TestStep{
			{
				Config: entityLabelConfig(entityID),
				Check: resource.ComposeTestCheckFunc(
					captureID(addr, &registryID),
					captureID("homeassistant_label.backup", &backupID),
					entityLabels(entityID, both, nil),
				),
			},
			{
				// Renamed in the UI: entity_id only selects the entity, so the plan is empty and
				// the label stays.
				PreConfig: func() { renameEntity(t, entityID, renamed) },
				Config:    entityLabelConfig(entityID),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "entity_id", entityID),
					resource.TestCheckResourceAttrPtr(addr, "id", &registryID),
					entityLabels(renamed, both, nil),
				),
			},
			{
				// The label removed in the UI after the rename: the resource stays, and an in-place
				// update adds the label back to the renamed entity, found by its registry ID.
				PreConfig: func() {
					if _, err := client.Entities(haClient(t).WS).Update(t.Context(), renamed, map[string]any{"labels": []string{mine.LabelID}}); err != nil {
						t.Fatal(err)
					}
				},
				Config: entityLabelConfig(entityID),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "entity_id", entityID),
					resource.TestCheckResourceAttrPtr(addr, "id", &registryID),
					entityLabels(renamed, both, nil),
				),
			},
			{
				// The config follows the rename: an in-place update of the state only.
				Config: entityLabelConfig(renamed),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "entity_id", renamed),
					resource.TestCheckResourceAttrPtr(addr, "id", &registryID),
					entityLabels(renamed, both, nil),
				),
			},
			{
				// Another entity: the label moves in place, and the moon entity keeps its own label.
				Config: entityLabelConfig(other),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "entity_id", other),
					resource.TestCheckResourceAttrWith(addr, "id", func(v string) error {
						if v == "" || v == registryID {
							return fmt.Errorf("id = %q, want the other entity's", v)
						}
						return nil
					}),
					entityLabels(other, []*string{&backupID}, []*string{&mine.LabelID}),
					entityLabels(renamed, []*string{&mine.LabelID}, []*string{&backupID}),
				),
			},
			{
				ResourceName:                         addr,
				ImportState:                          true,
				ImportStateIdFunc:                    func(*terraform.State) (string, error) { return other + "/" + backupID, nil },
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "id",
			},
			{
				// Destroying the resource, with the label kept, removes the label from the entity.
				Config: entityLabelConfig(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroy)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					entityLabels(other, nil, both),
					entityLabels(renamed, []*string{&mine.LabelID}, []*string{&backupID}),
				),
			},
		},
	})
}

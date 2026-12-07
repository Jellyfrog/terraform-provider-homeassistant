resource "homeassistant_label" "energy_report" {
  name = "Energy report"
}

# Adds the label to the entity. Labels set in the UI stay on it, and a rename in the UI keeps the
# label on the renamed entity.
resource "homeassistant_entity_label" "washer_power" {
  entity_id = "sensor.washer_power"
  label_id  = homeassistant_label.energy_report.id
}

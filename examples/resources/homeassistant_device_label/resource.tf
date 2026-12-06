resource "homeassistant_label" "backup" {
  name        = "Backup"
  description = "Devices the backup job includes."
}

data "homeassistant_devices" "esphome" {
  integration = "esphome"
}

# Adds the label to every ESPHome device. Labels set in the UI stay on the devices.
resource "homeassistant_device_label" "backup" {
  for_each  = toset(data.homeassistant_devices.esphome.devices[*].device_id)
  device_id = each.key
  label_id  = homeassistant_label.backup.id
}

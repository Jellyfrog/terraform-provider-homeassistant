# A user who logs in with a username and password, and the person that tracks them.
resource "homeassistant_user" "jane" {
  name     = "Jane"
  username = "jane"
  password = var.jane_password
  group    = "user"
}

resource "homeassistant_person" "jane" {
  name            = "Jane"
  user_id         = homeassistant_user.jane.id
  device_trackers = ["device_tracker.jane_phone"]
}

# A user without a password login, e.g. for a wall tablet that logs in with a token.
resource "homeassistant_user" "wall_tablet" {
  name       = "Wall tablet"
  group      = "read-only"
  local_only = true
}

variable "jane_password" {
  type      = string
  sensitive = true
}

# Registries: floors, areas, labels, entity and device settings

All of these use the WebSocket transport. The hierarchy is: Floor → Area → Device → Entity.
Labels apply across all of them. Devices and entities are created by integrations. The provider
may create the config entry behind them ([integrations.md](integrations.md)), and resources such
as helpers and automations bring their own entities, but this file only *edits* registry entries.

## Generated-ID resources (ADR-0009)

Floor, area, and label share this behaviour:

- `id` is optional and computed. If it is unset, HA assigns `slugify(name)`.
- **Create:**
  1. If `id` is set, validate it as a slug (`slugify(id) == id`) and create with `name = id`.
  2. Otherwise create with `name`. Unset attributes are left out of the create: HA's area create
     rejects `null`, and floor and label are created the same way. Update sends `null` to clear
     a field.
  3. Check that the returned ID equals the expected one (`id`, or the provider's own
     `slugify(name)`, which must match HA's slugify). On a mismatch, delete the object again and
     fail. The message names the clashing ID and the ways out.
  4. If `id` is set, `update` the object to `name`. If that fails, delete the object again and
     fail.

  HA itself rejects a create or rename to a name that another object already uses (compared
  case- and whitespace-insensitively). The provider surfaces that error with the same ways out.
- **Slugify:** `client.Slugify` ports HA's `util.slugify` (python-slugify with `_` as
  separator). It transliterates with go-unidecode, corrected by a table of the code points where
  HA's text-unidecode differs. `scripts/gen-slug-tables.sh` regenerates that table from an HA
  image. The table stays under text-unidecode's Artistic License, not MPL-2.0; the script writes
  the license header, and `THIRD_PARTY_NOTICES.md` holds the attribution.
- **Update:** in place, including `name`. Changing `id` forces replacement.
- **Read:** list and find by ID. If missing → remove from state.
- **Import:** by ID.

### `homeassistant_floor`

Commands: `config/floor_registry/list|create|update|delete` (key `floor_id`).

| Argument | Type | |
|---|---|---|
| `name` | string | required |
| `id` | string | optional, computed |
| `level` | number | optional; an integer, as HA requires |
| `icon` | string | optional |
| `aliases` | set(string) | optional; defaults to `[]`, which is what HA reports for none |

### `homeassistant_area`

Commands: `config/area_registry/list|create|update|delete` (key `area_id`).

| Argument | Type | |
|---|---|---|
| `name` | string | required |
| `id` | string | optional, computed |
| `floor_id` | string | optional; changing it moves the area in place |
| `icon` | string | optional |
| `aliases` | set(string) | optional; defaults to `[]`, which is what HA reports for none |
| `labels` | set(string) | optional; label IDs; defaults to `[]`, as for `aliases` |
| `picture` | string | optional |
| `temperature_entity_id` | string | optional; HA requires an existing `sensor` with device class `temperature` |
| `humidity_entity_id` | string | optional; HA requires an existing `sensor` with device class `humidity` |

### `homeassistant_label`

Commands: `config/label_registry/list|create|update|delete` (key `label_id`).

| Argument | Type | |
|---|---|---|
| `name` | string | required |
| `id` | string | optional, computed |
| `color` | string | optional; `#RRGGBB` or a theme color such as `indigo` |
| `icon` | string | optional |
| `description` | string | optional |

## Settings resources (ADR-0010)

These edit registry entries owned by integrations. They are **field-granular**:

- Only attributes set in config are sent, read into state, or compared.
- **Create:** poll with backoff until the entry exists (`timeouts = { create = "…" }`, default
  60s), then send an `update` with the set fields. On timeout, the error names the entry and
  suggests checking the ID, the integration, and the timeout.
- **Update:** send the changed fields. A field removed from config is reset to its default.
- **Delete:** reset the configured fields to defaults (`null`, or `[]` for labels). If the entry
  is gone, do nothing. A `hidden` or `disabled` that is `false` in state is left alone: there is
  nothing of the user's to reset.
- **Read:** if the entry is missing → remove from state. Set attributes are refreshed, so a
  change made elsewhere to a configured field shows as drift; unset ones stay null.
- **Import:** by entity ID or device ID. The imported state manages no field; the first plan
  sets the configured ones.

### `homeassistant_entity_settings`

Commands: `config/entity_registry/get`, `config/entity_registry/list`,
`config/entity_registry/update`.
ID: the registry `id` (ADR-0025). Import ID: `entity_id`.

```hcl
resource "homeassistant_entity_settings" "ceiling" {
  entity_id = "light.bedroom_ceiling"
  name      = "Ceiling Light"
  area_id   = homeassistant_area.bedroom.id
  labels    = [homeassistant_label.managed.id]
}
```

| Argument | Type | Reset value |
|---|---|---|
| `entity_id` | string, required; selects the entity on create, renames it in place afterwards | not reset |
| `name` | string | `null` (back to the integration's name) |
| `use_integration_name` | bool, only `true`; conflicts with `name`. Writes `name: null`; reads `true` only if `name` is `null` (`""` is drift) (ADR-0030) | not reset |
| `icon` | string | `null` |
| `area_id` | string | `null` (inherits the device's area) |
| `inherit_area` | bool, only `true`; conflicts with `area_id`. Writes `area_id: null`; reads `true` only if `area_id` is `null` (ADR-0030) | not reset |
| `labels` | set(string); the complete list (for single labels, see `homeassistant_entity_label`) | `[]` |
| `hidden` | bool → `hidden_by: "user"`, or `null` if it was `"user"` | `null` if `true` |
| `disabled` | bool → `disabled_by: "user"`, or `null` if it was `"user"` | `null` if `true` |

Since HA 2026.12, HA rejects an `area_id` or a label that does not exist (`invalid_info`: "Area
'x' not found.", "Labels not found: …"), for entities and for devices. Before, it stored the ID as
given. HA checks only an `area_id` that changes and labels that are added, so a label that was
deleted elsewhere can stay in the list. A config that refers to the resources
(`homeassistant_area.x.id`) is created in the right order and never meets the error.

Since HA 2026.11, HA shows the device name in front of a `name` set here, as it always did for
the integration's name, unless the entity has an area of its own. Upgrading HA to 2026.11 strips
the device name from the front of stored names when the entity has no area of its own (entity
registry 1.24), so a config with `name = "Kitchen Lamp Power"` on the device "Kitchen Lamp" then
plans a change from `"Power"`. The provider passes `name` through unchanged and does not rewrite
it; the config has to drop the device name. Two details of the stripping show up in plans:

- The prefix match ignores case, and a name equal to the device name is stripped to `""`, not
  `null`. An entity named `CO2` on the device `Co2` then has `name = ""`, shows only the device
  name (`Co2`), and a config with `name = "CO2"` plans a change from `""`. Applying it shows
  "Co2 CO2".
- An all-lowercase first word of what remains is capitalised: `kitchen lamp power` on the device
  "Kitchen Lamp" becomes `Power`, so the planned change can differ in case, not only by the prefix.

For names it did not strip, the upgrade keeps the old `friendly_name` in a hidden `compat_name`.
HA drops it as soon as the entity's or its device's name changes, so `friendly_name` becomes
"device name + entity name" on the first rename after the upgrade, not at the upgrade itself.

`hidden_by` and `disabled_by` can also be set by integrations, devices, or config entries. The
provider maps the read-back value `"user"` to `true` and anything else to `false`, so `false`
means "not hidden or disabled by the user". It writes `"user"` for `true`, and writes `null` only
to clear a `"user"` value: a `false` never clears a flag that something else set. When `false`
becomes managed (create, or added to config), the provider reads the entry to find out whether
the user set the flag.

The entity is identified by its registry `id`, which a rename does not change:

- **Create:** wait for `entity_id` as for every settings resource, then record the entry's `id`.
- **Read:** `get` by the `entity_id` in state. If that is `not_found` or returns another `id`,
  `list` and find the entry by `id`. If none has it → remove from state. `entity_id` is always
  refreshed, so a rename made elsewhere shows as drift and the next apply renames it back. State
  without `id` (written before ADR-0025) gets it from the `get` by `entity_id`.
- **Update:** finds the entry by `id`, as Read does, and updates it under its current
  `entity_id`: with `-refresh=false`, the `entity_id` in state may be stale, or another entity's.
  A changed `entity_id` is sent as `new_entity_id`, together with the other changed fields, in one
  `update`. HA rejects an `entity_id` that another entity has, or one in another
  domain; the error suggests `tofu apply -replace=<address>` to manage another entity instead.
- **Delete:** finds the entry by `id`, as Update does. Resets the other configured fields on the
  entity's current `entity_id`, and keeps that entity ID. If the entry is gone, by `id`, there is
  nothing to reset.
- A resource in `for_each` keyed by entity ID changes address when it is renamed. A `moved`
  block keeps it, and the resource docs show one:

  ```hcl
  resource "homeassistant_entity_settings" "lights" {
    for_each  = toset(["light.desk", "light.shelf"]) # was "light.office"
    entity_id = each.key
    area_id   = homeassistant_area.office.id
  }

  moved {
    from = homeassistant_entity_settings.lights["light.office"]
    to   = homeassistant_entity_settings.lights["light.desk"]
  }
  ```

| Computed | |
|---|---|
| `id` | registry ID of the entity |
| `platform` | integration that owns the entity |
| `device_id` | |
| `original_name` | name before the override |

### `homeassistant_device_settings`

Commands: `config/device_registry/list` (filtered by ID), `config/device_registry/update`.
ID and import ID: `device_id`.

| Argument | Type | Reset value |
|---|---|---|
| `device_id` | string, required, forces replacement | — |
| `name_by_user` | string | `null` |
| `area_id` | string | `null` |
| `labels` | set(string); the complete list (for single labels, see `homeassistant_device_label`) | `[]` |
| `disabled` | bool → `disabled_by: "user"`, or `null` if it was `"user"` | `null` if `true` |

As for entities, `disabled_by` can also be set by integrations or config entries; the provider
reads `"user"` as `true`, and `false` only clears a `"user"` value. Disabling a device disables
its entities too.

| Computed |
|---|
| `name`, `manufacturer`, `model`, `sw_version`, `hw_version`, `identifiers` (list(list(string))), `config_entries` (list(string)) |

## Label resources

`labels` on a settings resource is the complete list. A label resource instead puts one label on
one device or entity and leaves the entry's other labels alone, so labels set in the UI or by other
configurations stay.

HA has no command for one label: the registries' `update` takes the complete `labels` list. So
each write reads the entry, edits its list, and writes it back. From the read to the write, the
provider holds a lock per entry (`device:<device_id>`, `entity:<registry id>`), so label resources
on one entry that Tofu applies in parallel keep each other's label. The lock covers one provider
instance only: another provider configuration, or a UI edit in between, can still lose a label,
which then shows as drift.

- **Create:** wait for the entry, as for the settings resources (`timeouts = { create = "…" }`,
  default 60s). Then add the label and write the list, if the label isn't there yet.
- **Read:** if the entry is gone, or doesn't have the label, remove from state. The next plan then
  re-creates the resource, which adds the label again. Labels added elsewhere cause no diff.
- **Update:** `device_id` and `label_id` force replacement; the entity's `entity_id` changes in
  place (below).
- **Delete:** remove the label and write the list. It does this even if the entry had the label
  before the resource existed (ADR-0010: earlier values are not restored). A gone entry or label
  needs nothing.
- **Import:** `<device_id>/<label_id>` or `<entity_id>/<label_id>`. Label IDs are slugs and never
  contain `/`.

Don't combine a label resource with `labels` on a settings resource of the same entry: the list
removes the label on every apply, and the label resource adds it back. Two label resources for the
same entry and label both read as present, and destroying either removes the label; with a changed
resource address, a `moved` block keeps one resource. Since HA
2026.12, the label must exist; refer to `homeassistant_label.x.id`.

```hcl
data "homeassistant_devices" "esphome" {
  integration = "esphome"
}

resource "homeassistant_device_label" "backup" {
  for_each  = toset(data.homeassistant_devices.esphome.devices[*].device_id)
  device_id = each.key
  label_id  = homeassistant_label.backup.id
}
```

### `homeassistant_device_label`

Commands: `config/device_registry/list` (filtered by ID), `config/device_registry/update`.

| Argument | Type |
|---|---|
| `device_id` | string, required, forces replacement |
| `label_id` | string, required, forces replacement |

### `homeassistant_entity_label`

Commands: `config/entity_registry/get`, `config/entity_registry/list`,
`config/entity_registry/update`.

| Argument | Type |
|---|---|
| `entity_id` | string, required; selects the entity; a change moves the label in place |
| `label_id` | string, required, forces replacement |

| Computed | |
|---|---|
| `id` | registry ID of the entity |

The entity is found by its registry `id` (ADR-0025), with `get` by `entity_id` first and `list`
only if that misses or returns another `id`. Unlike entity settings, `entity_id` only selects the
entity. Read does not write a rename made elsewhere to state, so the plan stays empty and the label
stays on the renamed entity. After an import, the first Read fills in `id` from the `get` by
`entity_id`. If a write fails because the entity was renamed in between, the entity is found again
by `id` and the write is retried once.

A changed `entity_id` is an in-place update (`id` is planned unknown):

- Update waits for the new `entity_id` (`timeouts = { update = "…" }`, default 60s).
- Same registry `id` as in state (the config follows a rename made elsewhere): only the state
  changes.
- Another entity: add the label to it, then remove it from the old entity (a gone old entity is
  fine), and take its `id`. If the removal fails, the state keeps the old entity and the next apply
  retries.

A replacement would lose the label when old and new name the same entity (`create_before_destroy`,
or after a rename): the create finds the label present, and the destroy removes it.

## Data sources

- `homeassistant_areas` — `config/area_registry/list`. `areas` is a list of objects with
  `area_id`, `name`, `floor_id`, `icon`, `aliases`, `labels`, sorted by `area_id`.
- `homeassistant_area` — the same list, matched by exactly one of `area_id` or `name` (compared
  exactly). Zero or multiple matches is an error.
- `homeassistant_devices` — `config/device_registry/list`. Filters, all compared exactly:
  `integration` (resolved through the domain of the config entries from `config_entries/get`; an
  unknown domain matches nothing), `manufacturer`, `model`, `area_id`, `label` (a label ID).
  `devices` is a list of objects with `device_id`, `name`, `name_by_user`, `manufacturer`,
  `model`, `sw_version`, `area_id`, `labels`, `config_entries`, `identifiers` and `connections`
  (each list(list(string)), `[domain or type, value]` pairs, empty rather than null, the pairs
  sorted since HA keeps them as sets), sorted by `device_id`.
- `homeassistant_device` — matched by exactly one of `device_id`, `name` or `identifier`. `name`
  is compared with `name_by_user` first, then, only if no device matches that way, with `name`.
  `identifier` (list(string) of two elements) matches the devices whose `identifiers` contain
  that exact pair; it stays stable when a device is renamed. Ambiguous matches are an error. A
  configured `name` stays as given in state, even if it matched `name_by_user`.

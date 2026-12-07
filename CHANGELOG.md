# Changelog

All notable changes to this provider are listed here. Versions follow semver: from v1.0 on,
breaking changes land only in major versions. Before v1.0 they could land in minor versions.
Breaking changes are marked **Breaking** (ADR-0018, ADR-0019).

## Unreleased

- New resources `homeassistant_device_label` and `homeassistant_entity_label`: one label on a
  device or entity, leaving its other labels alone, so labels set in the UI stay.
  `labels` on the settings resources remains the complete list. Don't use both for one device or
  entity. Removing `labels` from a settings resource removes every label. To switch to the label
  resources, remove `labels` and add them, then, before applying, run `tofu state rm` and
  `tofu import` on the settings resource, so that it no longer manages the list.
- Supports Home Assistant 2026.7 to 2026.12, the six most recent releases (ADR-0003). CI tests
  2026.7.4 and 2026.12.0.
- Home Assistant 2026.12 removes `cost_adjustment_day` from the grid sources of the Energy
  dashboard. A `homeassistant_energy_preferences` that writes the key plans a change once after
  the Home Assistant upgrade. Apply it, or remove the key from the configuration. Home Assistant
  before 2026.12 still requires the key.
- Home Assistant 2026.12 adds gas devices (`device_consumption_gas`) to the Energy dashboard.
  `homeassistant_energy_preferences` does not manage them yet and leaves them as they are.
- Home Assistant 2026.12 rejects an `area_id` or a label that does not exist on
  `homeassistant_entity_settings` and `homeassistant_device_settings`. Before, it stored the ID.
  Refer to the `homeassistant_area` or `homeassistant_label` resource
  (`homeassistant_area.kitchen.id`) instead of writing the ID.
- Fixed: a rejected `homeassistant_automation` or `homeassistant_script` shows Home Assistant's
  message again. Home Assistant 2026.12 answers with a longer body, of which the provider showed
  the first 512 bytes as raw JSON.
- New resource `homeassistant_user`: a user (`name`, `group`, `is_active`, `local_only`) with an
  optional login: `username` and a sensitive `password`, which is kept in state; the plan warns
  about an empty one. Changing the username or password of an existing user needs the
  owner's token; the plan warns when the provider's token is not the owner's. Import by ID or
  username; the owner, system-generated users, and users with more than one login cannot be
  managed (#93).
- New resource `homeassistant_person`: a person (`name`, `user_id`, `device_trackers`,
  `picture`) with a generated ID (ADR-0009). Persons defined in YAML cannot be managed (#93).
- New data source `homeassistant_entity_registry` lists the entity registry
  (`config/entity_registry/list`), including disabled entities, with `device_id`, `domain`,
  `platform`, and `entity_category` filters. Each entry has `id`, `entity_id`, `unique_id`,
  `platform`, `device_id`, `entity_category`, `disabled_by`, and `hidden_by`. One read and a `for`
  expression find the primary entities of many devices (#89, #90).
- New resources `homeassistant_assist_pipeline` and `homeassistant_preferred_assist_pipeline`: Assist
  pipelines (conversation agent, speech-to-text, text-to-speech, wake word) and which one is
  preferred (#119).
- New resource `homeassistant_scheduler_schedule` and data source
  `homeassistant_scheduler_schedules` for the schedules of the Scheduler integration (the backend
  of the scheduler card, a custom integration from HACS, version 3.3), e.g. weekly heating plans
  (ADR-0031). Timeslots run actions at fixed times or relative to the sun, with optional
  conditions. Times, weekdays, dates and overlapping timeslots are checked at plan time. Changes
  update the schedule in place and keep its `schedule_id`, except a new `name`, which replaces it.
  Like an edit in the card, an update runs the actions of the active timeslot again; changing only
  `enabled` does not.
  Edits made in the card show as drift. `enabled` is optional: unset, switching the schedule in
  Home Assistant is no drift. Import by `schedule_id`. Without the integration, the provider and
  all other resources keep working, and these fail with an error that says how to install it; the
  plan only warns, so a `homeassistant_integration` for `scheduler` can set it up in the same apply
  (#118).

## 1.1.0

Supports Home Assistant 2026.6 to 2026.11. No breaking changes: state from 1.0.0 upgrades without
changes. Read the "Changed" entry for `homeassistant_entity_settings` if a configuration changes
`entity_id`, and the Home Assistant 2026.11 entries before upgrading Home Assistant.

- `homeassistant_entity_settings` gets `use_integration_name = true` and `inherit_area = true`
  (ADR-0030). They make sure the entity has no name or no area of its own, even one set
  elsewhere: a name or area read back from Home Assistant shows as drift, and applying clears it.
  This includes the `""` names that the 2026.11 upgrade leaves. Before, the resource could clear
  only a name or area that it had managed itself (#97).
- Supports Home Assistant 2026.6 to 2026.11, the six most recent releases (ADR-0003). CI tests
  2026.6.4 and 2026.11.0.
- Home Assistant 2026.11 shows the device name in front of an entity name set by the user,
  unless the entity has an area of its own, and its upgrade strips the device name from the front
  of those entities' stored names. A `homeassistant_entity_settings` whose `name` starts with the
  device name then plans a change after the upgrade: drop the device name from `name` (`Power`,
  not `Kitchen Lamp Power`) instead of applying it. Entities with an area of their own keep their
  stored name and plan no change. The prefix match ignores case: a name equal to the device name
  (`CO2` on the device `Co2`) becomes `""`, so `name = "CO2"` then plans a change from `""` and
  would show "Co2 CO2". An all-lowercase rest is capitalised (`kitchen lamp power` becomes
  `Power`), so the planned change can differ only in case. Lookups by `friendly_name`
  (`homeassistant_entities` `name_pattern`) can break as well (#98).
- New resource `homeassistant_energy_preferences`: the Energy dashboard's sources and tracked devices,
  as dynamic `energy_sources`, `device_consumption` and `device_consumption_water`. There is one per
  instance. Create fails if non-empty preferences already exist (import them), and destroy resets
  them to empty lists (#63).
- New resources `homeassistant_counter`, `homeassistant_timer` and `homeassistant_schedule`, with
  import and plan-time validation. They are typed like the `input_*` helpers. Weekdays of a
  schedule are attributes (`monday` to `sunday`), each a list of `{ from, to }` time ranges. Times
  and a timer's `duration` must be written the way Home Assistant stores them (`07:00:00`,
  `0:05:00`). A time range's custom `data` is an optional JSON string (`data = jsonencode({ price = 0.12 })`),
  compared by value, so key order and number spelling never show as a diff.
- New resource `homeassistant_lovelace_resource`: a Lovelace resource (`url`, `type`), e.g. the
  JavaScript of a custom card that a dashboard uses. Import by ID or URL (#91).
- Security: the provider binary is built with Go 1.26.9 (`toolchain` in `go.mod`) instead of
  1.26.0, and `google.golang.org/grpc` (1.83.2), `golang.org/x/net` (0.60.0),
  `golang.org/x/crypto` (0.57.0) and `github.com/moby/go-archive` (0.3.0, tests only) are
  updated. `govulncheck` reported reachable vulnerabilities before (11 in modules, at least 10 in
  the Go 1.26.0 standard library: HTTP/2 memory and CPU exhaustion and crashes in the plugin's
  gRPC server, `crypto/tls`, `net/url`) and none after.
- Security: `github.com/klauspost/compress` (tests only) is updated to 1.20.2 for GO-2026-6865, a
  panic on two-block zstd frames that `govulncheck` reports as reachable.
- CI: a `Security` workflow runs `govulncheck`, `gosec`, CodeQL and Trivy (dependency CVEs and
  committed secrets) on every PR, on `main` and weekly. Reachable vulnerabilities, `gosec` findings
  of medium severity or above, and fixable CRITICAL/HIGH Trivy findings fail the run; everything
  else goes to code scanning alerts.
- Fixed: reading the device registry no longer fails when Home Assistant stores `sw_version`,
  `hw_version` or an `identifiers` component as a number, as some integrations do (a Broadlink
  firmware version, a numeric identifier component); those values are exposed as strings (#79).
- New resource `homeassistant_default_dashboard`: the config of the built-in default ("Overview")
  dashboard, which has no `url_path` and so could not be managed or imported with
  `homeassistant_dashboard`. Import ID `default`. Create fails if the dashboard already has a
  saved config (import it instead); destroy deletes the saved config, so Home Assistant
  generates the dashboard automatically again (#66).
- `homeassistant_integration`: config flows that show a menu, e.g. the template and group
  helpers. The menu's step answers with `next_step_id`, the chosen option:
  `steps = { user = { next_step_id = "sensor" }, sensor = { ... } }` (#65).
- New resource `homeassistant_integration_options`: sets the options of a config entry through
  its options flow, e.g. a threshold's limits or a utility meter's source sensor, for entries made
  in the UI or by `homeassistant_integration`. Only the fields in `steps` are managed. Home
  Assistant shows only the flow's first form without saving, so import reads the options of the
  first form, and only changes to its fields made outside Tofu show up as drift (#64).
- Fixed: cancelling a Home Assistant WebSocket command just as it was sent (e.g. Ctrl-C during
  an apply) could close the connection that other commands share, failing them with
  `ErrConnectionLost`; the cancel now ends only that command, and a command cancelled before
  it is sent is not sent.
- New resource `homeassistant_integration_subentry`: creates a config subentry, e.g. a
  `forecast_solar` plane or a conversation agent of an AI integration, by answering its subentry
  flow with `steps`, like `homeassistant_integration`. Changed `steps` or `sensitive_steps` run
  the subentry's reconfigure flow where its type has one, which keeps the subentry and its devices
  and entities; other types are replaced. Import by `<entry_id>/<subentry_id>` (#67). `steps` is
  optional, so `tofu plan -generate-config-out` after an import writes a configuration that plans
  without errors (`steps = null`); only creating or replacing a subentry needs `steps` or
  `sensitive_steps`. While both are null before or after a change, as after an import, the steps
  are only recorded or forgotten, without a reconfigure or a replacement.
- `homeassistant_integration`: `steps` is optional, so `tofu plan -generate-config-out` after an
  import writes a configuration that plans without errors (`steps = null`). Only creating or
  replacing an entry needs a step, in `steps` or, for a form of secrets only, in
  `sensitive_steps`; a plan that would do it without one fails before anything is deleted.
  Removing recorded steps from the configuration plans an in-place update that only forgets them,
  instead of failing. After upgrading, a state with recorded steps plans no changes, with or
  without `ignore_changes`.
- Changed: `homeassistant_entity_settings` follows the entity's registry ID, exposed as the new
  computed `id` (ADR-0025, #83). Changing `entity_id` now renames the entity in place instead of
  replacing the resource, and a rename made in the UI shows as a change of `entity_id` instead of
  removing the resource from state. Destroy does not rename the entity back. State from earlier
  versions gets `id` on the next refresh. A `for_each` keyed by entity ID needs a `moved` block
  for a rename (see the resource docs).
  If your configuration changes `entity_id` to point the resource at another entity that already
  exists, the result differs from 1.0.0. 1.0.0 replaced the resource: it reset the configured
  fields on the old entity and set them on the new one. Now the plan shows an in-place rename,
  and the apply fails with Home Assistant's "Entity with this ID is already registered" and a
  hint. Nothing changes in Home Assistant, and the state still points at the old entity. To
  switch entities, run `tofu apply -replace=<address>`. The same goes for an entity ID in another
  domain, which 1.0.0 also replaced: Home Assistant doesn't rename across domains, so the apply
  fails with its error and the hint. A change to an entity ID that no entity has used to time
  out. Now it renames the entity.
- `homeassistant_devices` and `homeassistant_device` expose `identifiers` and `connections`, and
  `homeassistant_device` can look a device up by `identifier` (e.g.
  `["mqtt", "zigbee2mqtt_0x00158d0004aaf230"]`), which does not change when the device is renamed
  (#88).
- `homeassistant_area` and `homeassistant_device` no longer reject a configuration in which a
  lookup attribute is unknown at plan time, for example `name` together with an `identifier` that
  comes from another resource. Read checks that exactly one is set when all values are known
  (#94 review).

## 1.0.0

The first stable release. From here on, breaking changes to resources, attributes or state
land only in a new major version. Upgrading from 0.1.0: read the two **Breaking** entries first.

- **Breaking:** `homeassistant_entity_settings` and `homeassistant_device_settings`:
  `hidden = false` and `disabled = false` now mean "not hidden or disabled by the user". They
  clear a flag the user set, but no longer clear one set by an integration, device, or config
  entry, and destroy leaves a `false` flag alone. Before, create and destroy wrote `null` and
  could re-enable a device that its config entry had disabled, or fail on an entity of a
  disabled device. To enable something an integration disabled, change it in Home Assistant
  (#39).
- **Breaking:** `homeassistant_automation`, `homeassistant_script`, `homeassistant_scene`: create
  fails if an item with the `id` already exists, e.g. one made in the UI, instead of silently
  replacing it. Import it with `tofu import`, or choose another `id` (ADR-0024, #41).
- Data source `homeassistant_entities`: new `hidden` filter, and a `hidden` flag on each entry of
  `entities`, so lookups can skip hidden duplicates (#30).
- Data source `homeassistant_entities`: new `device_id` filter, for telling apart entities with the same
  friendly name on different devices (#30).
- Ctrl-C during a create no longer leaves a half-created floor, area, label, input helper, or
  dashboard behind in Home Assistant: the rollback delete runs even when the run is cancelled.
- Config-flow errors explain what to do: `already_configured` and `single_instance_allowed`
  suggest importing the existing entry, `cannot_connect` and `invalid_auth` point at the network
  and the credentials.
- A create of a floor, area, label, or input helper that fails because Home Assistant is
  unreachable no longer suggests a name clash.
- Deleting an integration warns when Home Assistant needs a restart to finish removing it.
- `examples/demo/`: a demo against a fresh Home Assistant in Docker (one automation template
  for every area, automations from YAML files, drift, dashboards per area), recorded in
  `docs/demo.cast`.
- `examples/`: ten use-case configurations taken from a real home (automations from YAML files
  and templates, entity lookups, floors, areas and labels, scenes and remotes, solar- and
  presence-driven automations, generated dashboards), indexed in `examples/README.md`.
- `homeassistant_automation`, `homeassistant_script`, `homeassistant_scene`: new
  `timeouts = { create }` (default 60s) for the wait until Home Assistant has reloaded the new
  item. The wait polls with backoff (#41).
- `homeassistant_automation`, `homeassistant_script`, `homeassistant_scene`: a refresh no longer
  downloads every state of the instance per resource. Scripts need no lookup, automations and
  scenes read only their own entity's state (#41).
- Home Assistant's validation error for a rejected `config` of an automation, script, scene, or
  dashboard is shown on the `config` attribute (#41).
- Plan-time checks of `url_path`, `entity_id`, config-item `id`, and the fixed-choice and
  numeric-range attributes now use the standard validators of the plugin framework. Their errors
  read "Attribute <name> must …, got: <value>"; the `url_path` and `entity_id` errors still give
  an example of a valid value (#43).
- Fixed: `homeassistant_automation`, `homeassistant_script`, `homeassistant_scene`: a config
  with keys that Home Assistant renames on save (`trigger`, `condition`, `action` at the top
  level, `service` in action steps) no longer shows a diff after every apply. The provider records
  what Home Assistant stored after its own write and compares later reads against it
  (ADR-0023). States from v0.1.0 show the diff once more, until the next apply (#36).
- Fixed: WebSocket client: a command that times out now drops the connection, so a dead
  (half-open) connection no longer makes every later command time out; the next command dials
  again. A dial that times out (Home Assistant down or firewalled) is now reported as
  unreachable, with the `-refresh=false` hint, and commands waiting for a shared dial give up
  when their own context ends (#38).

## 0.1.0

First release with the v0.1 feature set.

- Data source `homeassistant_entity`: state and attributes of one entity.
- Data source `homeassistant_template`: renders a Jinja template on the instance.
- Data source `homeassistant_entities`: lists entities, filtered by domain, area, label, device
  class, or a glob on the friendly name.
- Resource `homeassistant_floor`, with import.
- Resource `homeassistant_automation`, with import. `config` takes the automation as an object,
  e.g. from `yamldecode(file(...))`.
- Resource `homeassistant_input_boolean`, with import.
- Provider functions `tile_card`, `entities_card`, `heading_card` and `grid_section`, which build
  dashboard cards and sections for `homeassistant_dashboard`.
- Provider functions `state_trigger`, `numeric_state_trigger`, `time_trigger`, `state_condition`,
  `time_condition`, `action` and `delay`, which build automation and script steps.
- Resource `homeassistant_area`, with import.
- Resource `homeassistant_script`, with import. `config` takes the script as an object, e.g. from
  `yamldecode(file(...))`; `entity_id` is `script.<id>`.
- Resource `homeassistant_scene`, with import. `config` takes the scene as an object, e.g. from
  `yamldecode(file(...))`.
- Resources `homeassistant_input_number`, `homeassistant_input_text`, `homeassistant_input_select`,
  `homeassistant_input_datetime` and `homeassistant_input_button`, with import and plan-time
  validation.
- Resource `homeassistant_integration`, with import: creates a config entry by answering its
  config flow with `steps`, with secrets in `sensitive_steps`.
- Data source `homeassistant_integration`: one config entry by domain and optional title.
- Data sources `homeassistant_areas` and `homeassistant_area` (by ID or name).
- Data sources `homeassistant_devices`, filtered by integration, manufacturer, model, area, or
  label, and `homeassistant_device` (by ID or name).
- Resource `homeassistant_entity_settings`, with import: name, icon, area, labels, hidden and
  disabled of an entity an integration owns. Only the configured attributes are managed and,
  on destroy, reset.
- Resource `homeassistant_device_settings`, with import: name, area, labels and disabled of a
  device an integration owns, with the same field-granular semantics as
  `homeassistant_entity_settings`.
- Resource `homeassistant_esphome`, with import: adds an ESPHome device by `host`, with
  `noise_psk`, and sets `allow_service_calls` and `subscribe_logs`. Changing `host`, `port` or
  `password` reconfigures the entry in place.
- Resource `homeassistant_mqtt`, with import: the MQTT broker connection, with TLS and
  WebSockets, plus discovery and birth and will messages. Broker changes reconfigure the entry in
  place, and options go through the options flow.

## 0.0.1

First pre-release.

- Provider configuration: `url`, `token`, `insecure` and `timeout`, as attributes or as
  `HOMEASSISTANT_*` environment variables.
- Data source `homeassistant_config`.
- Resource `homeassistant_label`.
- Resource `homeassistant_dashboard`.

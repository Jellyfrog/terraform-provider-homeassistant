---
status: done
depends_on: [013, 014, 038]
adrs: [0010, 0025]
spec: [registries.md, overview.md]
---

# homeassistant_device_label and homeassistant_entity_label

`labels` on the settings resources is the complete list, so labels set in the UI are removed on the
next apply. These resources add one label each and leave the entry's other labels alone.

## Scope
- `homeassistant_device_label` (`device_id`, `label_id`) and `homeassistant_entity_label`
  (`entity_id`, `label_id`, computed registry `id`). Every argument except the entity's
  `entity_id` forces replacement. A changed `entity_id` moves the label in place.
- Read-modify-write of the entry's `labels` under a lock per entry, held from the read to the
  write.
- The entity resource follows the registry `id` (ADR-0025). A rename made elsewhere is not drift,
  and a write that fails because of one is retried once on the renamed entity.
- The waits for a device and an entity move from methods of the settings resources to
  `awaitDeviceEntry` / `awaitEntityEntry`, shared with the label resources.
- The `labels` descriptions of the settings resources point to the new resources.
- Docs, examples (`for_each` over the `homeassistant_devices` data source), spec, CHANGELOG.

## Acceptance criteria
- [x] Create adds the label and keeps labels set before (unit test, acceptance test).
- [x] Several label resources on one device in one apply: every label ends up on it (unit test
      with a fake registry that fails without the lock; acceptance test).
- [x] A label removed in the UI: the plan re-creates the resource, and apply adds it back.
- [x] A label added in the UI causes no diff.
- [x] Destroy removes only the resource's label. A gone entry or label is not an error.
- [x] Entity renamed in the UI: the plan is empty and the label stays. Changing `entity_id` in
      config to the new name is an in-place update that writes nothing; `id` is unchanged.
- [x] Changing `entity_id` to another entity moves the label in place: added there, removed from
      the old entity, `id` updated. A gone old entity is not an error.
- [x] Destroying the entity label alone, with the label kept, removes it from the entity.
- [x] Import by `<device_id>/<label_id>` and `<entity_id>/<label_id>`; malformed IDs are an error.

## Notes
- No `_upgrade` acceptance test yet: no released version has these resources. Add one once a
  release has them.

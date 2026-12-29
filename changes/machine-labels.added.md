- **Say what a machine has, with a label set through the API.** Whoever
  installs something on a machine can say so: `PUT
  /api/v0/runners/{id}/labels/claude@2.1.358`, with a key at permissions.
  `DELETE` on the same path removes it. A label is a name, or a name and a
  version after `@`. A label set this way stays on the machine: the runner's
  beats, a restart and a new sign-in of the machine keep it. A job that asks for
  labels matches it as it matches the runner's `-labels`. Each set and each
  removal is recorded, as `runner.label_set` and `runner.label_removed`, with
  the machine, the label and who did it. In `GET /api/v0/runners`, `labels` now
  holds both kinds and the new `labels_set` lists the ones set through the API.
  `-labels` keeps working as before and now also takes `name@version`. A
  control that is not yet updated refuses such a label in a runner's beat.

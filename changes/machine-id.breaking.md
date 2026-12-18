- **Runner ids in the API are now machine ids.** A machine has one id,
  `con_` and 16 hex digits, which it makes once and keeps in its data folder.
  `GET /api/v0/runners` lists it as `id`, and `GET /api/v0/runners/{id}`,
  `POST /api/v0/runners/{id}/remove` and
  `PUT /api/v0/runners/{id}/turns-at-once` take it. A `run_` id answers 404:
  a script that saved one uses the machine id instead. The `runner` field of
  the harnesses, folders, a session's copy, plan usage and the `runner.*`
  events names the machine too. Events stored before this release keep the
  `run_` id they were written with.
- **Approving a machine answers 204, with no body.** The machine is listed by
  its machine id, which `agentbus join` now sends from its data folder.
- **A machine that joins again keeps its row.** Running `agentbus join` again
  on the same data folder no longer leaves a second row: the machine keeps
  its turns at once, and its sessions keep taking turns.

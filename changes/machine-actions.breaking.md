- **One route asks a machine to act.** `POST /api/v0/folders`,
  `POST /api/v0/folder-lists`, `POST /api/v0/folder-makes` and
  `GET /api/v0/folder-checks/{id}` are removed. Send
  `POST /api/v0/machine-actions` with `kind` `folder.check`, `folder.list` or
  `folder.make`, and read the answer at `GET /api/v0/machine-actions/{id}`:
  `queued`, then `done` with `result`, or `refused`. A typed folder's 202 from
  `POST /api/v0/workspaces` and `POST /api/v0/sessions` is now this shape.

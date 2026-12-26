- **A turn asks an agent with one call.** `POST /api/v0/turns` with an agent and
  a prompt, sent by a turn, now does what `POST /api/v0/sessions` and then
  `POST /api/v0/turns` did: the new session opens where the asking turn works,
  or in a copy of its own for an agent that may do less, and the asker hears the
  result once. `report` (done, every or none) on the same call says when. The
  asking turn's key must allow `createSession` as well as `startTurn`, unless
  the call names a folder.

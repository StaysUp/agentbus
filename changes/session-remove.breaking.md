- **`DELETE /api/v0/sessions/{id}` removes a session for good,** with every
  session its turns opened. Running turns are stopped, and waiting ones are
  withdrawn. Each machine removes the scratch folder, the session's home and its
  copy, with any work in it that was not applied. Your folder is never touched,
  and the record stays.
- **See first what it would end:** `GET /api/v0/sessions/{id}/made`.
- **Archive is gone.** `PATCH /api/v0/sessions/{id}` with `archived` or `closed`
  answers 410. The list hides removed sessions; `?removed=true` shows them, in
  place of `?archived=true`. A turn sent to a removed session is 409.
- **A key's lines decide who may remove,** by `removeSession`, at the level
  delete. A turn may never remove the session it runs in, or one above it.

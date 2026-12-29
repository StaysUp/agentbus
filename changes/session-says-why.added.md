- **A session says why it takes no more turns.** `GET /api/v0/sessions` and
  `GET /api/v0/sessions/{id}` have a new field, `why`: one sentence, in the same
  words a message sent there is refused with. It is there when the session's
  agent or machine was removed, when a key its agent needs has ended, and for
  every other cause that stops its turns for good. `resumable` is then false.
  It stayed true for most of them before.
  A folder check whose reason is too long to show is named, so you can read the
  reason there.

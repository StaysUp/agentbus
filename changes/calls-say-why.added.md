- **One read says why a turn's model calls failed.** Each call in
  `GET /api/v0/turns/{id}/calls` now has its error, and says when the model or
  the tools changed from the call before. `GET /api/v0/turns/{id}` counts the
  failed calls by error, in `failed_calls`. Both work for past turns.
  From this release on, a failed call also has the vendor's error type and
  request id, and a call says what AgentBus left out of the session's history.

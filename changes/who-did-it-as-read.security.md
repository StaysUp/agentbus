- **Who did something is told only to a reader who may read them.** An
  event's `by` (its key, session, turn and agent) is now left out, whole, for
  a caller who may not read each of them, on every event and at any depth, as
  `runner.label_set` did alone. `secret.set` and `secret.removed` told it to
  any caller who could list secrets, and so did, each to its own readers,
  `key.*`, `signin.*`, `settings.changed`, `integration.*`, `session.archived`,
  an agent's turn on `action.refused`, and, in older records,
  `approval.decided` and the copy events.

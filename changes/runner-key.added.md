- **Each machine records the key it joined with**: the one that made its join
  code, the one that approved it, or the root key for `agentbus up`'s own
  runner. `GET /api/v0/runners` and the `runner.enrolled` event say it as
  `key_id`. Nothing acts on it yet.

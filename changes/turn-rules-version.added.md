- **A turn says the rules version it ran under:** `GET /api/v0/turns` and
  `GET /api/v0/turns/{id}` carry `rules_version`, the value its `turn.started`
  records, so one read of a turn says what decided its commands, tools and
  calls.

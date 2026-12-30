- **A turn says the rules version it ran under:** `GET /api/v0/turns` and
  `GET /api/v0/turns/{id}` carry `rules_version`, the value its `turn.started`
  records: the settings it took when it started. One read of a turn says which
  settings it ran under.

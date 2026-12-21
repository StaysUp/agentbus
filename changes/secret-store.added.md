- **Control has a secret store.** `PUT /api/v0/secrets/{kind}/{name}` sets a
  secret, such as `model/anthropic`, and `DELETE` removes it. A write names
  the version it read (`If-Match`), or `If-None-Match: *` for a new name.
  `GET /api/v0/secrets` lists names, versions, when and by whom. A secret is
  never read back. Each change is recorded as `secret.set` or
  `secret.removed`, with the name and who, never the value. Secrets are plain
  text files (0600) in control's data folder, not encrypted. Nothing uses
  them yet: model keys still go through `/api/v0/subscriptions/{name}/key`.

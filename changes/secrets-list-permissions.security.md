- **A Copy or Sandbox turn no longer reads the secrets' list**:
  `GET /api/v0/secrets` is now at level permissions, as setting and removing
  a secret are, and answers such a turn 403 (it answered 200 with the names).
  An API key and a Direct turn read it as before.

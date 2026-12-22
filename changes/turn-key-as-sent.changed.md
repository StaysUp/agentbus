- **A turn's `idempotency_key` matches the request exactly as sent, and is
  its caller's.** An agent or folder by name is another request than by id
  (409). An agent's key is its own session's; the person's API keys share
  theirs, as before.
- **A retry sent across this upgrade does not find its turn.** The person's
  gets 409 (check `GET /api/v0/turns` before sending a new key); an agent's
  starts a new turn.
- **A downgrade may fail to open the queue** once two callers used the same
  key. Upgrade again to this release.

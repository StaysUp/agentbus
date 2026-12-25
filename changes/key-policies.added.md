- **Change a key's policy** with `PATCH /api/v0/keys/{id}` and the version you
  read; a stale one answers 409. A key may only narrow itself, and a key above
  it may give back what it took away.
- **Read one key** with `GET /api/v0/keys/{id}`, the one you call with at
  `/keys/me`, and what a revoke would end, and which turns go on, at
  `/keys/{id}/made`.
- **Signing in to the cockpit again ends nothing.** What you make in the browser
  belongs to the key the sign-in acts with.
- **Make an agent that may do less** with `policy` on `POST /api/v0/agents`: its
  own key takes the lines.
- **A cockpit sign-in takes no policy.** Change the key it holds; the refusal
  names it.

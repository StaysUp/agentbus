- **Revoking an API key rejects requests and streams opened concurrently with
  the revoke.** A request authenticated just before `DELETE /api/v0/keys/{id}`
  (or cockpit key eviction) could register after cancellation ran and keep an
  event stream open.

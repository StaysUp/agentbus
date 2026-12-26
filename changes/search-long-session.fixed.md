- **Searching a long session is fast.** A page of
  `GET /api/v0/sessions/{id}/search` no longer reads every call of the
  session, on the first page or a later one. The hits and their order
  are the same, and a cursor from before still works. After the upgrade, AgentBus prepares older sessions in
  the background; until it reaches one, searching it takes as long as before.

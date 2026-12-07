- **A restarted runner reads as still checking** until it probes again:
  `reported_at` in `GET /api/v0/runners` is absent until then, as for a new
  runner, so a client no longer shows the last process's sign-ins.

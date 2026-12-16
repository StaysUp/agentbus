- **A queued apply, discard, update or close that is stopped or revoked
  has an outcome.** Its `GET /api/v0/workspaces/{id}/outcome` answered 404
  for good. It now reads the failed outcome, like one whose runner was lost.

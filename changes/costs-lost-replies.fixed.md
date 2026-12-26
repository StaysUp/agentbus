- The total of `GET /api/v0/costs` says it is incomplete (`cost_complete` is
  false) when a session lost every reply it had in the range. It read as a
  complete total before, `$0` when no other session had a call.

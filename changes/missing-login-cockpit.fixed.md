- **Missing-login errors point to the cockpit** (`Library -> Agents` ->
  `Logins`) instead of `GET /api/v0/runners`, while API callers still find
  `logins[].line` in the runner API description.

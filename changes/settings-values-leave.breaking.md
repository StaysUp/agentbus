- **The cost cap, the idle days and the instructions text left Settings.** No
  cost stops work now: `GET /api/v0/costs` says what it cost. No session is
  archived by itself: you archive one. What you want an agent to be told is its
  description, or your folder's `AGENTS.md`. `GET` and `PUT
  /api/v0/settings/instructions` are gone, and so are `limits` and
  `archive_idle_days` in the policy: a request that sends one gets 400.
- **A turn an agent or AgentBus starts stops at 180 minutes,** or at the
  `timeout_minutes` its request names, up to 240. No setting changes the 180.
  Your own turns have no limit, as before.
- **Before you upgrade, copy your own instructions text if you wrote one:**
  `GET /api/v0/settings/instructions` on the old release shows it. The new one
  tells it to no turn and has no route that shows it. A turn limit you set above
  180 minutes, or turned off, no longer applies either.

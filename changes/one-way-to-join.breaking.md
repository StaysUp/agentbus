- **A machine joins with a join code, and no other way.** `agentbus join` no
  longer shows a code for you to approve at control. Make the code first: the
  cockpit's Machines page, Add machine, or `POST /api/v0/runners/codes`. A
  machine that joined before goes on working. `agentbus join` of 0.8.0 and this
  release do not work with each other's control: run the same release on both
  to join a machine (#997).
- **The routes that approved a waiting machine are gone:**
  `POST /api/v0/runners/pending/{id}/approve` and `.../refuse`, and the runner
  protocol's `/api/v0/runner/login`. `pending` in `GET /api/v0/runners` is
  always an empty list. The events `runner.asked` and `runner.declined` are no
  longer written (#997).

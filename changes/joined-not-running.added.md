- **A machine that joined but does not run says so,** and what to run on it, in
  place of "no connected machine has claude". A machine that ran and went away
  reads differently. `GET /api/v0/runners` has `never_connected` and
  `not_running` for it, and a machine is `online` only once its runner runs, no
  longer for a minute after it joins (#997).

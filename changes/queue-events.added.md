- **The event stream says when a turn is asked and taken, and when an on comes
  or goes.** `GET /api/v0/events` has four new kinds: `turn.asked` (a turn
  appeared in `GET /api/v0/turns`), `turn.taken` (a runner started on it, and
  makes its copy next), `on.registered` and `on.removed` (with why). A client
  can follow them in place of polling `GET /api/v0/turns` and
  `GET /api/v0/ons`. Each is stored once, and carries ids and reasons, never a
  prompt. A message a running turn takes in as a note is no turn, and gets no
  `turn.asked`. Turns and ons from before the upgrade get none.

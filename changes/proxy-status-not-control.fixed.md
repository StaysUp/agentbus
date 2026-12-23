- **A proxy's 404 while control restarts no longer stops a running turn.** A
  runner read any 404 to its heartbeat as "this turn is no longer yours" and
  stopped the turn, and other refusals from a proxy in front of control could
  end a turn's setup, its changes or a restarted runner's sign-in. A runner now
  takes a status as control's only when control marked the reply as its own,
  and waits out any other as it waits out control being away.
- **One call that never gets through no longer holds a turn.** When control
  answers a runner but one call of a turn does not reach it (a proxy that
  refuses a big record batch with 413, or answers one route 503), the runner
  stops waiting after three tries in a row: the turn's end goes without what
  did not get through, and a record batch kept for later is tried less and
  less often instead of every two seconds. The turn's finish itself is tried
  for at least the attempt's lease first, so a proxy with one bad backend
  does not make a turn that finished well end as lost.

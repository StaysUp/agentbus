- **Continuing a session reads control a few times**, however many turns it
  has and however many calls its last turn made: a runner reads an earlier
  turn once, whole, and a long session's turns for the history budget in two
  reads, where it read control once per call and twice per turn (#1035). The
  history is built once before the turn starts, and its first model call uses
  it. The runner protocol is 29: update control first.

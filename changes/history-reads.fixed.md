- **Continuing a session reads control a few times**, where a runner read it
  once per call of the last turn and twice per turn of the session (#1035):
  the same few for 4,000 turns as for 10, however large the turns: each read
  is one stream from one walk of control's record.
  The history is built once before the turn starts, and its first model call
  uses it. The runner protocol is 29: update control first.

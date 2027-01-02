- **Continuing a session reads control a few times**, where a runner read it
  once per call of the last turn and twice per turn of the session (#1035):
  the same few for 4,000 turns as for 10, and one more for each 16 MiB read.
  The history is built once before the turn starts, and its first model call
  uses it. The runner protocol is 29: update control first.

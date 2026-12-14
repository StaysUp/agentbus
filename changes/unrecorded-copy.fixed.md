- Automatic cleanup keeps unrecorded workspace edits, including after a runner
  stops mid-turn and on upgrade from older workspace snapshots. Discard resets
  those edits. A failed reset keeps the original files and checkpoints, and an
  interrupted replacement is recovered before the copy is used again.

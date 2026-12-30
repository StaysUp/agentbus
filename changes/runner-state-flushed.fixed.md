- **A power cut no longer empties a runner's kept turn ends or its outbox.**
  The runner now puts each on the disk before it takes its name, as it does a
  turn's place, and its own identity and state file too. Before, after a cut
  the next runner found empty files, skipped them, and a turn's end or the
  rest of its record never reached control. Each turn now waits a
  few ms more for the disk on Linux, and a few tens of ms on a Mac.

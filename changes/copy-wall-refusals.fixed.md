- **zsh here-documents and macOS `tar` work in Copy and Sandbox.** zsh's
  temp files (`TMPPREFIX`) go in the turn's own temp folder, and `$TMPDIR`
  ends in a slash, as macOS's does.
- **Go no longer makes refused writes for its telemetry in Copy and
  Sandbox.** Its counts go to the session's cache, and your `go telemetry`
  setting still holds there.
- **A refused write in the system's temp folder says what to do:** use
  `$TMPDIR`, and give `mktemp` a template there.
- **The record shows the refused writes that matter.** Writes an agent's
  CLI makes that the wall refuses on purpose are marked `expected` and no
  longer use up a turn's 20. Names that differ only in a random part are
  one event with a `count`.

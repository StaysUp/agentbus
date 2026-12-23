- **A walled turn's `$TMPDIR` is short and its own:**
  `/tmp/ab-<uid>/<runner>/<turn>/`, about 31 bytes, made for the turn and
  removed when it ends. A Unix socket there fits under macOS's 104-byte
  limit, so agents and tests no longer fall back to the shared `/tmp`. A
  runner clears what a crash left in its own folder there as it starts, and
  never another runner's. A runner inside an agent's turn uses that turn's
  `$TMPDIR` instead.

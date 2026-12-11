- **A Claude Code turn after one that announced connector tools no longer
  fails with 400.** Its replayed history drops the earlier process's
  `tool_addition` and `tool_removal` blocks when the new process announces
  no tools of its own.

- **A walled Codex turn starts on Linux** on a machine where Codex never ran
  outside a wall. The runner now makes Codex's `installation_id` and
  `thread-writer-locks` in `~/.codex` when they are missing; before, the
  turn failed at start with "Read-only file system".

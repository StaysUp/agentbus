- **`agentbus doctor` checks a machine before the first run.** One line per
  check, each failed one with its fix: which agents are on PATH and whether
  each is logged in here, the keys set, whether Copy and Sandbox turns can
  run here (the wall a runner builds, and how Copy copies a folder), the
  data folder and its free space, and whether the cockpit is packed in. It
  needs no service running, leaves nothing behind, and exits 1 when a check
  fails (#148).

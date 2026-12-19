- **A long prompt starts the turn** on Claude Code and Codex: the prompt goes
  on stdin, not the command line, so one over 128 KiB no longer fails to start
  on Linux, and it no longer shows in the process list. A command line still
  too long (Antigravity) now says so.

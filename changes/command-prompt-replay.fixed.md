- **A Claude Code turn whose prompt runs a command or skill continues its
  session** (a command of the project, the user or a plugin). Claude Code
  sends such a prompt as the command's name and arguments, then its text, and
  own replay did not read that as the prompt: such a turn after a session's
  first failed with `replay.failed`.

- **A Claude Code turn whose prompt runs a command or a skill has its reply
  again** (a command of the project, the user or a plugin, `/init`). Its calls
  were marked as side calls, so the turn ended with no reply (#574). `/review`
  and a skill with `context: fork` still end with none.

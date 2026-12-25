- **A stopped turn's script no longer starts its next line.** When a turn ended or
  was stopped, a script's running command could be stopped a moment before the
  script itself, which then went on to its next command. AgentBus now stops the
  script first.

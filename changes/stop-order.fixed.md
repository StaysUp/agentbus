- **A stopped turn's script does not go on to its next line.** When a turn ended
  or was stopped, a script's running command could be stopped a moment before
  the script itself, which then started its next command. AgentBus now stops the
  script first. A script that ignores the stop still runs until it is forced to
  end, 5 seconds later.

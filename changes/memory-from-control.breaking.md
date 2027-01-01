- **An agent's memory files are now the same on every machine.** AgentBus holds
  them, and each turn starts with a read-only copy of them as they are then.
  Before, each home was given a file once, and an edit of the agent never
  reached it. Update every runner to get this.
- **A memory file an agent changed in its home no longer stays in place.** Its
  next turn there moves the file to `memory-kept` in the home and writes yours.
  The turn's `run.started` names it in `home_kept`. This holds for files changed
  before the update too: look there for notes you want, and add them to the
  agent's `memory`. A home keeps the newest 100 such files.
- **A file taken out of `memory` leaves each home** at the agent's next turn
  there. Files given before the update and already taken out stay.
- **Two memory files may no longer have paths that differ only in the case of
  their letters,** nor one path that is another's folder. Such an agent's turns
  end failed, saying so, until you edit it.

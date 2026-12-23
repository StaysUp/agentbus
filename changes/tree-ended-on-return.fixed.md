- **A turn or command that ends leaves nothing running.** One that left a
  process which ignores SIGTERM could be reported ended a moment before that
  process was. AgentBus now waits until it is gone, for a second at most.

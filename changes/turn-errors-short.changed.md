- **A failed turn's reason is short enough to read.** When a tool isn't logged
  in for an agent on a machine, the turn no longer carries the whole login
  command. It says where to copy it: the agent's page, or
  `GET /api/v0/runners`. Every sentence AgentBus writes as a turn's error now
  fits 300 bytes. A name or a path too long for that is said in plain words,
  and no sentence is cut.

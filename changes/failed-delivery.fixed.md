- **One result that cannot be delivered no longer stops the others.** When
  AgentBus could not read what an asked turn changed or replied, that could stop
  the results of other sessions too, for as long as it lasted. Now only what
  depends on it waits: with report `every`, the later results of the same
  session, and the report of a session that still waits for it.

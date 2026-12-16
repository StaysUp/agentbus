- **A harness's own side calls no longer read as the agent's reply.** A model
  call that offers no tools, such as Claude Code's auto-mode check of a
  command, is recorded on its turn with `side` on its events. It never ends
  the turn, is never the turn's reply or one of its answers, and AgentBus
  passes it on as the harness sent it. A cockpit can fold it under its turn.

- **A turn no longer stays open while its agent waits on a background job.**
  Claude Code and Codex end their turn with a result line. If the agent has
  not exited 10 seconds later, AgentBus ends it and what it started. The turn
  ends as the agent's result said, and its `run.ended` says `lingered`.
- **What a scratch `agentbus up` runs inside a turn now ends with that
  turn.** Its turns and commands carry the outer turn as `AGENTBUS_WITHIN`,
  so the outer turn's end and the process sweep stop them too.

- **A Claude Code turn that stops at its turn limit says why.** At that limit
  (`CLAUDE_CODE_MAX_TURNS`) Claude Code gives the reason in another field than
  its other errors. AgentBus did not read it, so the turn said that the agent
  "wrote no reason". When Claude Code then stayed up, such as for a slow
  `SessionEnd` hook, the failed turn read as completed.

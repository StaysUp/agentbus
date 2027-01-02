- **A name in code is no longer hidden as an AgentBus key.** Python's
  `abs_path.relative_to(root)` was recorded as `[hidden](root)`, so the next
  turn read changed code, and a later message that held it was refused.

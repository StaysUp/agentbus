- **An agent is told when its session runs in a new copy.** An archive, a
  close or AgentBus's own put-away removes a session's copy, and its next turn
  runs in a new one. The first agent turn there is now told so, and that work
  the earlier turns did, commands included, and nobody applied is not in it.
  Before, the agent could still report files from the old copy. The record
  keeps the words in the turn's `context.added`, or in `context` on its
  `turn.started` when they go before the prompt, as for Antigravity.

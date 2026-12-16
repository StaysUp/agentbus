- **Turns that an agent or AgentBus starts now have a time limit**, so a
  stuck one no longer holds its workspace until someone presses Stop. It
  is the new `[limits] max_minutes_per_agent_turn` setting, 180 minutes by
  default (0 turns it off). Your own turns have no limit, and
  `timeout_minutes` on a request is used instead. A turn past its limit
  ends failed and says so, and the agent that asked for it hears so.

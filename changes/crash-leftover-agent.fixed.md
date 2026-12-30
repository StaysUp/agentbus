- **After a crash, the old agent no longer works beside the session's next
  turn.** When AgentBus was killed and started again, the agent of the turn it
  cut off could still work while the next turn ran, for up to a minute. The
  runner now stops it before that turn starts.

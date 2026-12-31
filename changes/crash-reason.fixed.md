- **A turn cut off by a crash says why it failed** (#1021). When AgentBus and
  its runner were killed during a turn, the turn was failed with no error after
  the restart. It now says that the runner stopped answering, and to send the
  turn again.

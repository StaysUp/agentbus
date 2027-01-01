- **A call the agent leaves while it is prepared stops**: building its
  history, and the reads of control for it, end when the agent closes its
  connection, and the call goes to no vendor (#1036). Calls of one turn that
  need the same history share one build. A turn whose only open calls were
  never sent ends settled. The service log says `gateway.agent_left` with
  status 499, where it said 502.

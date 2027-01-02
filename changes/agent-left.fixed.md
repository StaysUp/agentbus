- **A call the agent leaves while it is prepared goes to no vendor** (#1036).
  Its history's build, and its reads of control, stop once no call of the
  turn waits for it, and keep nothing. A turn whose only open calls were never
  sent ends settled. A read of the history that fails refuses the call with a
  503, which Claude Code, Codex and OpenCode retry, where it could send the
  history over its budget. The service log says the agent
  left (`gateway.agent_left`, and status 499 on the request line), where it
  said 502.

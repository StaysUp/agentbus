- **A machine on a newer AgentBus says that control is older.** `agentbus join`,
  `agentbus runner` at its start, and a runner left up while control goes back
  now each say so in one line, with both versions, and to upgrade control first.
  Before, they said `HTTP 400`, or nothing.
- **`agentbus runner` waits for an older control** at its start and goes on by
  itself once control is updated. Before, it stopped, and had to be started
  again by hand.

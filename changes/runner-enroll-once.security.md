- **The built-in runner's enrollment token is better kept.** `agentbus up`
  hands it to its runner privately, no longer in the runner's environment.
  The token adds one runner only. A new runner can no longer take over a
  machine whose runner is still running: only `agentbus join`, which you
  approve, can do that.
- **A runner's report that names another machine** than the one it joined as
  is refused before any of its plan usage is recorded.

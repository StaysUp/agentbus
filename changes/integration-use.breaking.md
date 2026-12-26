- **A key decides who uses an integration.** The action is `use` on
  `Integration::<name>`, such as `Integration::github`. It covers the tools, the
  HTTP paths and git. A key you have not narrowed uses every integration, as
  before.
- **Each call has a level: read, write, send or delete.** The package says which.
  A push and opening a pull request are `write`. A key that forbids `send` does
  not list a sending tool, and cannot call one.
- **An agent you made from Builder, Designer or Reviewer before keeps the lines
  it had.** New ones may not write through an integration, so they neither push
  nor open a pull request. To hold an older one to that, add `forbid write` on
  `Integration::*` to its key.
- **A key you gave `read` alone no longer pushes.** It still fetches and reads.
- **No integration call waits for you.** An Allow, Ask or Forbid that named one,
  such as `tool:github_git_push`, does nothing now. Put a line on the agent's key
  instead.
- **A key's tool list has the integrations' tools it may use.** Only a turn's
  list had them before.
- **A refused call is an `action.refused`** with the line, the tool and its kind.
  It was a `tool.refused`.
- **The record names a tool that a service has and its package does not,** once,
  as `integration.tool_unoffered`. No agent is offered it.
- **If you write packages:** `tool:write` is a new kind, for a tool that makes or
  changes something and does not post in public. The policy presets `builder` and
  `poster` name an integration now, and `poster`'s input is `integration`.

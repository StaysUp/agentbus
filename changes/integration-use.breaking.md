- **A key decides who uses an integration.** The action is `use` on
  `Integration::<name>`, such as `Integration::github`. It covers the tools, the
  HTTP paths and git. A key you have not narrowed uses every integration, as
  before.
- **Each call has a level: read, write, send or delete.** The package says which.
  A push and opening a pull request are `write`. A key that forbids `send` does
  not list a sending tool, and cannot call one.
- **A key you gave `read` alone no longer pushes.** It still fetches and reads.
- **Your permission rules decide no integration call.** An Allow, Ask or Forbid
  that names one, such as `tool:github_git_push`, does nothing now. Settings
  lists it as not applying, and a new one is refused when you save it. Put a line
  on the agent's key instead. Nothing of an integration waits for you any more.
- **A key's tool list has the integrations' tools it may use.** Only a turn's
  list had them before.
- **A refused call is an `action.refused`** with the line, the tool and its kind.
  It was a `tool.refused`.
- **The record names a tool that a service has and its package does not,** once,
  as `integration.tool_unoffered`. No agent is offered it.
- **If you write packages:** `tool:write` is a new kind, for a tool that makes or
  changes something and does not post in public. The policy presets `builder` and
  `poster` name an integration now, and `poster`'s input is `integration`.

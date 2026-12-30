- **The record says when a file tool names a path outside the turn's folders.**
  A new event, `tool.outside`, names the call, for Claude Code, Codex, OpenCode
  and Antigravity, and `GET /api/v0/turns/{id}/tools` shows the call with
  `outside: true`. The turn's folders are the folder it works in and its own
  temp folder. Nothing is refused, and the agent is not told. A shell command
  is not marked: the record keeps the command. A Codex script is marked only
  when it is plain which patch it applies.

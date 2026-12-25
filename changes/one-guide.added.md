- **`read_api`**, a tool that makes one GET and is marked read-only, stands
  beside `call_api`. Both are now listed for a key as well as for a turn, so an
  assistant outside reaches all of AgentBus with a key and its tool server,
  `POST /api/v0/mcp`.
- **One guide for agents inside a turn and assistants outside**, at
  `/docs/llms.txt`. It is written anew around starting work, following it and
  asking another agent, and its first line names the version.

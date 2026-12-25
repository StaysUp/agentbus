- **AgentBus's own tools now have one plain name everywhere, such as
  `mcp__agentbus__ask_agent`.** Before, the name had random digits in it, and it
  changed each time the runner restarted. A session lost its tools' names at each
  restart, and a prompt, a permission or a script could not name a tool. Nothing
  random protects the tools: each call is checked with the turn's key, as before.
  The first turn of a session after the upgrade loads the tools again, and the
  model reads the session once at the full input price. You have nothing to do,
  with one exception: if a config of yours has an MCP server named `agentbus`, or
  a name that starts with `agentbus_`, rename it. Those names are AgentBus's own.
  A turn does not use a server of yours named `agentbus`, and Codex will not start
  if yours runs a command. One with a longer name is still loaded, and OpenCode
  runs its tools without asking, as it does AgentBus's.

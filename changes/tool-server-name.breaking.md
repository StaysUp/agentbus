- **AgentBus's own tools now have one plain name everywhere, such as
  `mcp__agentbus__ask_agent`.** Before, the name had random digits in it, and it
  changed each time the runner restarted. A session lost its tools' names at each
  restart, and a prompt, a permission or a script could not name a tool. Nothing
  random protects the tools: each call is checked with the turn's key, as before.
  The first turn of a session after the upgrade loads the tools again, and the
  model reads the session once at the full input price. You have nothing to do,
  with one exception: if a config of yours has an MCP server named `agentbus`,
  rename it. That name is AgentBus's own. A turn does not use a server of yours
  named `agentbus`, and Codex will not start if yours runs a command. A longer
  name, such as `agentbus_reports`, is yours. Outside the box, OpenCode still
  follows your own rules for it, because AgentBus allows only its own tools, each
  by its full name. One case to avoid there: OpenCode joins the server's name and
  the tool's name with `_`, and writes a dot or a space in them as `_` too. So a
  server `agentbus_ask` or `agentbus.ask` with a tool `agent` has the same full
  name as AgentBus's `ask_agent`, and OpenCode cannot tell them apart.

- **An agent with a home of its own uses the machine's Claude Code login.** A
  Claude Code agent made with `home: agent` from now on keeps its settings,
  sessions and memory in its own home, and its turns use the login of the
  machine that runs them: no login line to run for each agent. The agent's
  new `login` field says which login its turns use: `machine`, `home` (a
  login of the home's own, as Codex and Antigravity agents keep) or `none`
  (a key). An agent on a key never uses the machine's login. Agents saved
  before keep their own home's login and get no `login` field.
- **A Claude Code agent in such a home loads no MCP servers from the folder's
  `.mcp.json`.** Its turns get AgentBus's tools only. To give it a server, add
  an integration. The folder's own `CLAUDE.md` and `.claude` files still load
  as before. Codex and Antigravity agents still load what the folder names.
- **An agent package can give its agent memory files**, with `memory` in its
  spec: up to 20 `.md` files, written into the agent's own home on each
  machine. Each is given once to each home, and again for another tool when
  you change the agent's harness. From then on it is the agent's: AgentBus
  never overwrites or removes it. `memory` can also be set on an agent with
  `home: agent` made from now on.
- **A runner older than control's no longer starts these agents' turns.** The
  turn ends saying to update AgentBus on that machine.

- **A new agent is made only from a package.** `POST /api/v0/agents` with no
  package is refused with 400, and nothing is saved. Send
  `{"from": {"package": "claude"}}`, or the package of another tool: `codex`,
  `agy`, `opencode`. `GET /api/v0/packages?kind=agent` lists them. For an agent
  of your own, send a package's text in `file`. `name`, `description`, `model`,
  `access`, `policy` and the other fields still go over the package's. `harness`
  does not: another than the package's is refused, so use that tool's package,
  or the package's input, such as `"with": {"harness": "codex"}`. The packages
  named after a tool give the agent's key the line `forbid permissions`, except
  `box`. Send `"policy": {}` to keep every line of your own key, as a create with
  no package did. Agents you have keep working, and you edit them as before.

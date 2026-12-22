- **Packages: ready-made agents.** `GET /api/v0/packages` lists the agent
  packages bundled into the release from the public registry
  (StaysUp/agentbus-registry), and `GET /api/v0/packages/agent/{name}`
  reads one. `POST /api/v0/packages/check` and
  `agentbus packages check FILE...` check a package without storing it.

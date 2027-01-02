- **An agent can have skills, and any file in them.** Write each file with
  `PUT /api/v0/agents/{id}/files/{path}`, its bytes as the body. It is on every
  machine at the agent's next turn there. `GET` reads one and `DELETE` removes
  it. This holds for all four tools.
- **A package can carry an agent's skills too,** under `files`.
- **An agent's files have limits:** 1 MiB a file, and 2,000 files and 16 MiB an
  agent. A write over one is refused and says which.
- **The bytes of a file you replace or remove stay on control** in this release,
  in `files` in its data folder.

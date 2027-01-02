- **A key can hold rules for every agent below it.** Send `rules` with
  `PATCH /api/v0/keys/{id}`. Each turn is told the rules of every key above its
  agent's, from the top down, then the agent's role. Rules on your root key
  reach every key, one you gave to another person too. No agent can change the
  rules it is under. The turn's `context.added` shows what it was told, to all
  who may read the session: put nothing secret in rules.
- **OpenCode and Antigravity agents are now told their role,** and their rules,
  at the head of the message. So is a Codex agent whose `config.toml` sets
  `developer_instructions`. Your prompt in the record stays as you wrote it.
  With no rules, an Antigravity turn goes without its role when your message
  starts with `/`, which Antigravity runs as a command, or leaves no room for
  it. The turn's `turn.started` then says so in `unkept`.

- **A key can hold rules for every agent below it.** Send `rules` with
  `PATCH /api/v0/keys/{id}`. Each turn is told the rules of every key above its
  agent's, from the top down, then the agent's role. Rules on your root key
  reach every key, one you gave to another person too. No agent can change the
  rules it is under. The turn's `context.added` shows what it was told.
- **OpenCode and Antigravity agents are now told their role,** and their rules,
  in a home of their own. AgentBus writes them in the file the tool reads there,
  `AGENTS.md` or `GEMINI.md`, above the text `memory` has for it. Such a file an
  agent wrote itself is moved to `memory-kept` in the home.

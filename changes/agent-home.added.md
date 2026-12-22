- **An agent can have its own setup.** Create it with `home: agent`, and
  Claude Code and Codex read a config folder of the agent's own on each
  machine, not yours. It starts empty and lasts across the agent's sessions.
  `home` is set when the agent is created.
- The login comes from the **local login**, the login source of AgentBus on
  your own laptop: your login at its default place on that machine (Claude
  Code's default login, Codex's `~/.codex/auth.json`). A `CODEX_HOME` of
  your own is not reached.
- Release runner and control together: an older runner ignores `home` and
  runs the agent in your setup.

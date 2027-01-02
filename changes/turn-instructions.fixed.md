- **A turn is told only what instructs it now.** With own replay, the default, a
  Codex session still followed a rule, a role or an `AGENTS.md` after you changed
  or removed it: the old text stayed in the conversation. A Claude Code session
  never got a changed `CLAUDE.md` or memory index, nor an OpenCode session a
  changed `AGENTS.md` or skill. Now each turn gets them as they are when it
  starts, and no older copy is sent. Claude Code is told of new and changed
  skills too. Open sessions follow this at their next turn. While nothing
  changes, requests stay as they were and the prompt cache holds.

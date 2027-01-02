- **A turn is told only what instructs it now.** With own replay, the default, a
  Codex session still followed a rule, a role or an `AGENTS.md` after you changed
  or removed it: the old text stayed in the conversation. A Claude Code session
  never got a changed `CLAUDE.md` or memory index, nor an OpenCode session a
  changed `AGENTS.md` or skill, and OpenCode was sent its rules and role again
  for every earlier turn. Now each turn gets them once, as they are when it
  starts, and no older copy. Only Claude Code's skills differ: it is told of new
  and changed ones, and the older text stays. Open sessions follow this at their
  next turn. What you quote in a message is not taken for one of them. While
  nothing changes, the prompt cache holds.

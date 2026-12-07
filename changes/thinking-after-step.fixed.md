- **A Claude session you keep going no longer fails after its history is
  shortened** (#181). The `thinking` blocks from the first message a step
  changed on are left out, so Claude no longer answers 400 ("The block is
  bound to a different conversation"). A reply that held only reasoning becomes
  a note. Codex and OpenCode reasoning is not touched.

- **A Claude Code turn no longer fails with the 400 that asks for the
  `inline-tools` beta** (`tool_addition blocks require anthropic-beta`). A
  request that does not carry the beta is sent without the earlier turns'
  tool announcements, and they stay out for the rest of that turn.

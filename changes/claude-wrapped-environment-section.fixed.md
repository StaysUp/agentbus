- **A claude session's second and later turns no longer fail** with "the
  first system message has no \"# Environment\" section". Own replay now
  reads the first system message in either shape Claude Code sends it: the
  bare heading, or each section wrapped in its own `<system-reminder>` block.

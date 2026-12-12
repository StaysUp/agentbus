- **A new agent needs a mode.** `POST /api/v0/agents` without `mode`, or
  with a word other than `direct`, `copy` or `sandbox`, is refused with 400:
  `mode must be direct, copy or sandbox`. Before, it made a Copy agent. An
  edit that leaves `mode` out still keeps the agent's mode.

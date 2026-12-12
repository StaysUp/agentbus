- **A reply with nothing in it no longer stops a session** (#103). Claude,
  Codex and OpenCode now replay a new empty reply as a short note from
  AgentBus, and Claude drops whitespace-only text blocks. A session refused
  before this fix stays refused.

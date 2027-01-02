- **A session that its tool resumes is told its rules and role on every turn.**
  Claude Code and Codex keep the instructions a conversation began with, so with
  `-replay=false` a changed role did not reach the next turn, and the record said
  it did. And when the tool compacted the conversation, or after Claude Code's
  `/clear`, the rules and the role could be gone. Now each turn is told them
  again. After a change in them, in the names of the agent's memory files or in an
  `AGENTS.md` that AgentBus gives, the turn starts a new conversation, with the
  earlier turns as text. A session from 0.8.2 or before does so once, at its next
  turn.

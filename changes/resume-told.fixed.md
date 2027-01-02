- **A changed role or rule now reaches a session that its tool resumes.** Claude
  Code and Codex keep the instructions a conversation began with, so with
  `-replay=false` a changed role did not reach the next turn, and the record said
  it did. Such a turn now starts a new conversation, with the earlier turns as
  text. So it does when the agent's memory files get other names. While nothing
  changed, the tool resumes as before. After Claude Code's `/clear` each message
  tells the rules and the role. A session from 0.8.2 or before starts a new
  conversation once, at its next turn.

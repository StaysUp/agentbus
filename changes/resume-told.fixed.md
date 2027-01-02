- **A Claude Code or Codex turn that its tool resumes is told what holds now.**
  Both tools keep the instructions a conversation began with, so a changed role
  did not reach such a turn, and the record said it did. It is now told at the
  head of the message. This is for sessions without own replay, as with
  `-replay=false`. With no rules, a line that starts with `/` still runs as
  Claude Code's own command.

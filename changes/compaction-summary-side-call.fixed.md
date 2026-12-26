- **Claude Code's compaction summary is marked as a side call.** Its events
  carry `side` and `compaction_summary`, the request is passed on as sent, and
  it is never the turn's reply, its end, or the next turn's history. The marker
  matches the prompt's stable opening task line and closing sentence, not the
  version-specific wording, and accepts the prompt as a later text block after
  a tool result.

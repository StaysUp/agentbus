- **A note no longer breaks a Claude turn's history.** A note sent while
  Claude Code worked went after its own system message, so Anthropic refused
  the call. Claude Code then resent it in its older layout, and AgentBus read
  that as a compaction and sent the turn on without the session's history.
  Notes now go before that message. The older layout carries the history.
  A compaction needs the harness's summary. A refused call is never the next
  turn's history. Sessions that already hold the bad pair are read mended.
- **The record says when AgentBus changed a model call.** `model.responded`
  has `edited` (`notes`, `history`). A new `note.held` event says why notes
  waited for a later call.

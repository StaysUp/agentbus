- **A session's next turn reads its conversation from the prompt cache**
  instead of writing it all again. The tool server keeps one name per
  session. Who asked for a turn now comes after the history as a note,
  never in the system prompt. Claude Code's header is the session's first.
- **A model call the vendor refused is never a session's history.** The
  next turn is built from the last call the vendor accepted, with a note
  saying what came after it.
- **A turn never runs on less history without saying so.** When the record
  lacks part of an earlier turn, the turn's context names that turn, and a
  `history.missing` event records it.
- **OpenCode turns are told who asked for them.** They had no place for it
  before.

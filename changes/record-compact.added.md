- **`agentbus record compact` writes a smaller copy of the record.** With
  the service stopped, it writes `events.new.db` beside `events.db`. The copy
  leaves out transport copies and the search index, and keeps each call's
  large top values once. It then checks the copy against the record, event
  by event and call by call. `-runner` does the built-in runner's record, and
  leaves out the turns control holds whole. The record is never written.
- **It never fills the disk.** It stops before the disk's free space falls
  under `-floor` (2GB by default), measured as it writes, and removes what it
  wrote. A failed check or a Ctrl-C removes it too.
- **`agentbus record swap` puts the checked copy in place.** It runs only if
  both files are still the ones the check passed. The record stays beside it
  as `events.db.before-compact`, and nothing removes it.

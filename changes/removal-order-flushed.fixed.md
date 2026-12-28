- **A power cut no longer loses which turn last used a session's files.** The
  runner now puts that on the disk before the turn starts. Before, the file
  could be left empty, and archiving the session then failed to remove its home
  and its scratch folder each time.

- **A session in a workspace still being checked is accepted.** POST
  /api/v0/sessions no longer answers "no such workspace" while a typed
  folder is checked: its turns wait, then run, or end failed with the
  check's reason.

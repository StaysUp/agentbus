- **`POST /api/v0/sessions/{id}/files` puts an image into a Copy or Sandbox session's own folder**
  on its machine (up to 10 MiB per file, 50 files or 100 MiB per session) and
  returns its path, so any client can include that path in a turn's prompt for
  the agent to read. Direct workspaces are refused (409), since their turns
  already read the person's folder directly. Nothing is stored in control's
  database or blob store, and no download route is served. The folder sits
  beside the copy, read-only inside the turn's wall, so uploaded images never
  enter a diff or an apply and are removed when the workspace closes or is put away.

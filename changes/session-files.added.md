- **`POST /api/v0/sessions/{id}/files` puts an image into a session's own folder**
  on its machine (up to 10 MiB per file, 50 files or 100 MiB per session) and
  returns its path, so any client can include that path in a turn's prompt for
  the agent to read. Nothing is stored in control's database or blob store, and
  no download route is served. In Copy and Sandbox workspaces the folder sits
  beside the copy, read-only inside the turn's wall, so uploaded images never
  enter a diff or an apply and are removed when the workspace closes; in Direct
  workspaces they are removed when the session is cleaned up.

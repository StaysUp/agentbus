- **`POST /api/v0/sessions/{id}/files` puts an image into a session's own folder**
  on its machine and returns its path, so any client can include that path in a
  turn's prompt for the agent to read. Nothing is stored in control's database or
  blob store, and no download route is served. In Copy and Sandbox workspaces the
  folder sits beside the copy, read-only inside the turn's wall, so uploaded
  images never enter a diff or an apply and are removed when the workspace closes.

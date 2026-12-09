- **A session starts from an agent and a folder**: `POST /api/v0/sessions`
  takes `agent` with `folder_ref` (or `folder`), and the agent's mode picks
  the workspace. A copy agent gets a new copy, a sandbox agent a new
  Sandbox copy, and a direct agent the folder's direct workspace. Naming a
  workspace still works, and one wider than the agent's mode is refused.

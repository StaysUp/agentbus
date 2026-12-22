- **A turn names its agent and its folder by name.** `POST /api/v0/turns`
  takes `agent` as a saved agent's id or name, and a first turn may send
  `folder` (a folder's name, as `GET /api/v0/folders` lists it) or
  `folder_ref` in place of `session`: one call opens the session and starts
  its turn. When two folders share the name, add `on` (a machine's name or
  id); without it the answer is 409, naming each. An unknown agent, folder or
  machine is 400, naming it. Ids work as before. A first turn that is refused
  leaves nothing behind: no workspace, no session, and its key unused.

- **Each saved agent has a `mode`**: direct, copy or sandbox.
  `POST /api/v0/agents` and `PUT /api/v0/agents/{id}` take it; a new agent
  with none is copy, and an update with none keeps it. `GET /api/v0/agents`
  shows it.
- **A session's turns are held to its agent's mode.** A copy or sandbox
  agent's turn in a workspace that works in the folder as it is, or a sandbox
  agent's in a copy workspace, is refused with 409 and starts nothing. The
  409 names the agent, both modes, and the call that changes the agent's
  mode. A direct agent works in any workspace, in that workspace's mode.
- **Asking a narrower agent gets it its own workspace.** When `ask_agent` or
  `review_turn` asks an agent whose mode gives less room than the asker's
  workspace, its session opens in a new workspace of the agent's mode, marked
  `asked`. From a direct workspace it is a copy of the same folder. From a
  copy (a sandbox agent) it is made from the asker's copy as it is now, so
  the agent sees the unapplied work; its own changes there are never applied.
  Its `.git` is a repo of its own, as in any copy: no remote, hook, stash or
  reflog of the asker's comes with it. This holds for every workspace made
  from another's copy.
  The agent's writes stay in its workspace. Both tools now return the
  workspace. `POST /api/v0/sessions` takes `agent` for this.
- **A reviewer reads only what it reviews.** `review_turn`'s reviewer may read
  the reviewed turn (the turn, its diff, changes and record), or the asker's
  unapplied set, and nothing else of the asker's. A turn the asker may not
  read is refused with 403. `POST /api/v0/sessions` takes `reviews`.
- **An asked workspace is put away by itself.** When a turn in it ends with
  nothing to apply, stopped turns too, its copy is removed at once. With
  changes it stays until they are applied or discarded. A later turn in the
  session makes a fresh copy: from the asker's copy while that still holds
  the work it was made from, else from the folder.
- **On upgrade, each agent takes the mode of its latest session**, once.
  Existing workspaces keep their mode. ⚠️ An agent never used in a session,
  such as a default agent (claude, codex, agy), becomes **copy**, so its
  turns in a direct workspace now get 409. To set it direct, send
  `PUT /api/v0/agents/{id}` with its name, harness and access, and
  `"mode": "direct"`.

- **An agent's mode only says where its edits land:** in your folder, or in a
  copy. What the agent may do is up to the lines on its key.
- **A new Copy agent gets two lines on its key:** `forbid permissions` and
  `forbid applyWorkspace`. The reply to the create shows them in `policy`. If you
  send your own `policy`, or the package has one, the key gets only that. Add the
  two lines to it if you want them.
- **Changing an agent from Direct to Copy adds the two lines.** Changing it back
  takes none off. The reply says so.
- **A Copy agent can now read, stop and rename other sessions,** and remove their
  triggers. Before, it could only do that to its own work. To stop it, write a
  line, such as `{"forbid": [{"action": "stopTurn"}]}`. It still updates,
  discards and closes only its own copies.
- **A Direct agent can now apply any copy,** not only the ones its own session
  made. To stop it, write `{"forbid": [{"action": "applyWorkspace"}]}`.
- **An asked agent keeps its full key in a copy.** Before, a Direct agent asked
  by a Copy agent lost its permissions in the copy. Now it does not. If a Copy
  agent should not ask it, forbid `startTurn` on it.
- **A list with no `session` now holds every session the agent may read,** for a
  turn in a copy too. This holds for `GET /api/v0/turns` and `GET /api/v0/events`.

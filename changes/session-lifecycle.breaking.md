- **Archiving a session now removes its files.** Its own home and its
  workspace's copy go from every machine that holds them, with any work in
  the copy you did not apply. Nothing checks for such work first: apply what
  you want to keep. Your folder is never touched, and what happened stays in
  the record. A turn that runs then finishes first, and a machine that is off
  removes them when it is back. A copy that another open session of the
  workspace shares stays until that session is archived too.
- **AgentBus can archive idle sessions for you. It is off unless you turn it
  on.** Set `[workspaces] archive_idle_days` in Settings (Permissions) to a
  number of days. AgentBus then looks once a day, and archives each session
  with no turn or message for that long. Its home and copy go, with any work
  you did not apply. 0, the default, is off: no session goes by itself.
- **Only you archive a session by hand.** An agent's turn, in any mode, can no
  longer archive one; it can still rename one or bring one back.
- **A message to an archived session brings it back**, as `archived: false`
  does. Its next turn runs in a fresh copy of your folder and goes on from
  the record; an agent that kept its history in the session's home, such as
  Antigravity, gets the earlier turns as text.
- **Removing a saved agent removes its own home** (`home: agent`) from every
  machine it ran on, with the files it keeps there.
- The record says what went: each machine writes `files.removed` with the
  home, the copy, their bytes, the reason and the event that decided it.

  **Upgrade:** upgrade control and every machine together. An older runner
  refuses the removal, and the record says so. Sessions you archived and
  agents you removed before this release keep their files; to clear such a
  session, bring it back and archive it again.

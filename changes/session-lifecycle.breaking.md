- **Archiving a session now removes its files.** Its own home and its
  workspace's copy go from every machine that holds them, with any work in
  the copy you did not apply. Nothing checks for such work first: apply what
  you want to keep. Your folder is never touched, and what happened stays in
  the record. A turn that runs then finishes first, and a machine that is off
  removes them when it is back. A copy that another open session of the
  workspace shares stays until that session is archived too.
- **Sessions idle for 7 days are archived by themselves**, and so lose their
  home and copy. Set `[workspaces] archive_idle_days` in Settings
  (Permissions) to another number of days, or to 0 for never. AgentBus looks
  once a day, and first a day after you upgrade.
  **A day after the upgrade, every session idle for more than the set days is
  archived, so work in its copy that was not applied is gone.** To keep that
  work, apply it, or set `archive_idle_days` to 0, before that day is over.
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

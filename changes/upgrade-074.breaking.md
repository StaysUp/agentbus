- **Upgrade your data once.** Let your turns end, or stop them. Stop agentbus.
  Run `upgrade074`, which comes with this release, with your data folder:
  `upgrade074 ~/.local/share/agentbus`. Read what it prints, then start again.
  Until you run it, this release does not start on the folder.
- **From before 0.7.3, install 0.7.3 first** and run its `upgrade073`. That
  program is not in this release. The install script leaves an old one where it
  is.
- **Your agents run as before.** A Direct agent still runs with no box, and the
  keys above it are changed to allow it where they did not. A Copy agent's key
  gets `forbid permissions` and `forbid applyWorkspace`, which its mode did
  before.
- **What a Copy agent made keeps what it had.** Its keys and agents move up to
  the key above. Removing the Copy agent then no longer ends them. If the Copy
  agent's key had lines of its own, what it made stays there and loses those two
  things too. The upgrade names each one.
- **The upgrade says what changes for you:** the settings that stop applying,
  your instructions text, and what an agent may do now that it could not.
- **The way back.** The upgrade first copies `jobs.db` beside itself and prints
  the copy's name. Stop agentbus. Move `jobs.db` out of the folder, and
  `jobs.db-wal` and `jobs.db-shm` if they are there. Copy the copy to `jobs.db`,
  and start 0.7.3. What you did since the upgrade is not in it.

- **An Antigravity agent with its own home now uses only its home's own
  login**, as Claude Code and Codex agents can: agy keeps the login in a
  file in the home, and such an agent no longer uses your own agy login.
  Each home's `line` now starts with `env -u` for every variable the
  agent's turns there run without, and sets what they set (for agy, the
  SSH variables are removed, since they change where it stores the login,
  and D-Bus is off), so a sign-in over SSH stores the login where the turns
  look. A link to your login that an earlier turn left in such a home is
  removed on its next turn or probe; your own files are not touched.

  **Upgrade:** an agy agent with `home: agent` runs only once someone runs
  its home's line on each machine it runs on. `GET /api/v0/runners` lists
  each home's line under `logins`; until then its turns end with a sentence
  that names the line.

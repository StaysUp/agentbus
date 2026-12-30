- **A key sees only what it and the keys below it made.** Another key's agents,
  sessions, turns, events, costs, workspaces and automations are not listed,
  and by their id they are answered as ones that are not there (404). The root
  key sees everything, so a control with one key works as before.
- **To share, name it on the key that made it.** An allow line with an `on`,
  such as `read` on `Agent::Codex`, shows that agent to every key below that
  key, for the actions it names. A line with no `on` shares nothing.

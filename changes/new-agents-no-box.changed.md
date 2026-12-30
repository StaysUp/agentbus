- **A new agent runs without the box,** made by hand or from a package. It runs
  as you on its machine, like your terminal, and needs no srt there. Agents and
  keys you have do not change. A new agent still has the box, and the reply says
  why, if you send `box` `""`, if its key does not allow running without it, or
  if a turn in the box makes it.
- **The packages' keys let their agents run without the box,** and nothing else
  new. `forbid permissions` there now has `except: ["box"]`, and Steward and Gap
  Scout have the line `box` on `Box::none`. A key with an `allow` list that
  lacks `box` can no longer make those two with the package's own lines: it gets
  403. Send your own `policy` then.
- **`forbid permissions` stops an agent that has no box,** as it covers `box`
  too. Add `except: ["box"]` to that line. The reply to a change of a key now
  says whose turns it stops, and a turn it stops says what to add.
- **A new agent can edit any file your user account can.** With no box, the
  sandbox and permission checks of its tool are off too: Claude Code, Codex,
  OpenCode and Antigravity. So a new Codex agent can use `run_command`. On the
  machine control runs on, it can change AgentBus's own data as well.
- **Agents you saved before keep their tool's limits until 0.7.9,** also those
  with `box` `none`. A new agent made with `home: person` keeps them too, and so
  does any agent in a folder that holds AgentBus's own data folder. Claude Code keeps
  them on a machine whose runner runs as root, where it refuses to start without
  them. A Codex
  agent with those limits and no box cannot use `run_command`.

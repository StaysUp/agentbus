- **No agent runs in the box any more.** The notes of 0.7.8 named 0.7.9 for this.
  There is no 0.7.9: it is in this release. The box was a wall round an agent that
  limited where it could write. An agent you saved with it runs without it from
  its first turn on 0.8. It keeps its id, key, sessions, home and scratches.
  It can then read and change what your user account can on its machine. Before
  you update, look at the agents you kept in the box on purpose: move them to a
  machine that holds nothing they may not reach, or remove them.
- **An agent has no `box` setting any more.** `POST` and `PUT /api/v0/agents`
  refuse a request that sends it, with 400 that names `box`, whatever its value:
  leave it out. No
  reply has it. An agent you saved with one still loads and runs.
- **`box` is no word of a key's policy any more.** No key can stop an agent for
  running without the box. Before, each such turn ended failed. Now the agent
  runs. A key or a package that names `box` still loads. That line matches
  nothing, and `except: ["box"]` skips nothing. A new line that names it is saved
  with a warning. Nothing else a key allows or forbids changes.
- **If you go back to 0.7.8, look at your agents' box and your keys.** An agent you made or
  changed on 0.8 has no box setting, and 0.7.8 runs it in the box. Set
  `"box": "none"` on it there to run it as before. A key's line that names `box`
  counts again there: `forbid box` stops the agents under it that have no box.
- **Agents can now change AgentBus's own files** on their machine, also those that
  never had the box. With control there, that is its keys, its settings and its
  record. 0.7.8 told the file tools of an agent that reads your own setup to stay
  out of them. Run control on a machine with no agents if that matters to you.

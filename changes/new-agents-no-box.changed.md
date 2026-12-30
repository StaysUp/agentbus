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
- **A Codex agent with no box cannot use `run_command`.** Codex then keeps its
  own sandbox. To keep `run_command` until 0.7.9, make the agent with `box`
  `""`.

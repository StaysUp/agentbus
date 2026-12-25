- **A new Direct agent runs in the box,** a wall around your folder: it writes
  there and nowhere else. Save the agent with `"box": "none"` to run it with no
  wall, as before. The upgrade does that for each Direct agent you have.
- **An agent's key decides if it may run with no box.** The line is
  `{"action": "box", "on": "Box::none"}`. Your root key holds it, and so does
  every key you did not narrow. Without it, a turn that asks for no box ends
  failed and names the line. `forbid permissions` takes it away too, unless you
  add `"except": ["box"]`.
- **Update your runners.** A turn in the box in your folder itself waits while
  its machine's runner is of 0.7.3 or older.

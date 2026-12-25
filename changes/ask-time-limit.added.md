- **An agent can set a time limit when it asks another.** `ask_agent` and
  `start_agent` take `timeout_minutes`, from 1 to 240, as the API does. Without
  it the limit stays 180 minutes. A value out of bounds is refused before
  anything is made, for `run_command` too.

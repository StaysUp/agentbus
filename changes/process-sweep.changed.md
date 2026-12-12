- **A turn's end stops the processes it started**, detached ones too, as
  best it can: a process that clears its own environment can slip past.
  Before, a turn that finished by itself left its servers running. A
  restarted runner stops what its ended turns left, and closing a copy
  stops what still runs in it. Run a long-lived process in your turn or
  with `run_command`.

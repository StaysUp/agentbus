- **A turn that waits for a machine that is off says so.** When only one machine
  may run it and that one is not connected, `wait_reason` is `machine_offline`,
  and `wait_why` says what to run on the machine. It is so for an agent's turn
  and for a shell command.

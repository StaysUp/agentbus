- **`agentbus join` leaves the machine connected.** Once the machine has joined,
  the same command runs its runner, until Ctrl-C. It makes no background
  service, and prints the command one would run. `-add-only` adds the machine
  and starts no runner, as before (#997).

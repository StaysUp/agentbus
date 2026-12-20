- **A request to join a machine is taken only from a program.** Web pages can
  no longer ask to join or read the reply. `agentbus join` works as before.
- **A waiting machine whose id belongs to a machine running now says so**
  (`machine_online` on the Runners list), so you know approving it moves
  that machine.

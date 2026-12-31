- **A session opens only on a machine that has what its agent needs.** Before, it
  opened there and every turn was refused. It now gets 409 with the turn's words.
  An agent's new `cannot_run_on` lists those machines and why, and the cockpit's
  New session and login commands on the agent's page show only the others.

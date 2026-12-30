- **A machine needs no srt, Node.js or AppArmor profile** to take a turn. No
  turn waits for the box or is refused for it. `install.sh` offers the profile
  only with a release before 0.8, and `agentbus up` no longer asks for it.
- **The tool's own sandbox and permission checks are off for agents saved before
  0.7.8 too,** also with `home: person`. They stay on when the turn's working
  folder holds AgentBus's own data, and for Claude Code where the runner runs as
  root.
- **Update control first, then each machine soon after.** A machine on 0.8
  waits for control to be updated, and says so. On a machine still on 0.7.8, an
  agent saved with the box runs without it but keeps its tool's own limits, and a
  Codex agent there cannot hand over commands (`run_command`).
- **An agent uses your account's build caches.** The cache each agent had in the
  box, up to 1.3 GB each, is cleared by its runner a day after its last use, or
  sooner when the disk is short, and the space comes back. If one is left,
  remove the runner's `work/caches` folder yourself.

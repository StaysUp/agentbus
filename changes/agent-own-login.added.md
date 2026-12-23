- **An agent with its own home can sign in once on a machine**: each
  machine lists its agent homes under `logins` on `GET /api/v0/runners`,
  with each home's path, whether it is signed in, and `line`, the tool's
  own sign-in for that home (such as
  `CLAUDE_CONFIG_DIR=<home>/.claude claude auth login`). Run that line on
  the machine as you; the tool keeps and renews the login in the home.
  The agent's turns then use that login, not yours, and never a key or
  token set in the runner's environment or a settings file. Until it is
  signed in, a Claude Code or Codex agent uses your login there. Once its home has been
  read signed in, it never moves to your login on its own: if the tool
  reads it signed out, the turn ends and names the line to run again.
  `home` cannot be changed later: to use your login again, create another
  agent. Codex
  keeps that login in a file in the home. The agent's home never holds
  anything of your login: a Codex turn on your login runs with a Codex
  folder of its own for that turn, removed when it ends, and the next turn
  continues from AgentBus's record. Runner protocol 18: a runner sends
  `logins` only to a control of 18 or more, so run the same release on
  control and every runner.

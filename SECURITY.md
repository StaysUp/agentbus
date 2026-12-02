# Security

Thank you for helping keep AgentBus safe.

## Report a vulnerability privately

Email **security@staysup.io**. Do not open a public issue for a security problem.

Please include:

- What the problem is, and what an attacker could do with it.
- The steps to reproduce it, with the smallest example you can.
- The version (`agentbus version`) and the operating system.
- Any logs or output that show it, with secrets removed.

We reply in writing. We will confirm we received your report, tell you what we find, and let you
know when a fix is out.

## In scope

- **The gateway.** It sits between the agents and the model vendors and carries the user's sign-in.
- **Sign-ins and keys.** How AgentBus stores subscription sign-ins and API keys, and keeps them
  out of events, logs and files.
- **The walls.** Copy protects your code. Sandbox runs in Copy's srt wall with your permission
  rules on. Copy and Direct apply no rules, so subagents run there. A Codex Sandbox turn whose
  rules forbid edits is refused at its start.
  - **Copy.** The whole agent runs inside one srt wall. It may not write your project folders or
    AgentBus's data folder, nor read anything in the data folder (its token, sign-ins and record),
    and the agent's own writes reach your folder only through review and
    Apply. A way for those writes to reach your folder without Apply, to write those folders, or to
    read the data folder, is in scope. A read or write made through Docker is not: see below.
  - **Sandbox.** Copy's wall, plus your permission rules. A command or tool call that runs although
    a Forbid rule names it, or runs without waiting although an Ask rule names it, is in scope. So is
    a Codex Sandbox turn that edits when its rules forbid edits.
- **The API token.** The token that guards the API, and anything that would let a caller skip it.

## By design, not a vulnerability

- **Direct** has no wall and no rules. It works like your terminal.
- **Copy** can write outside the copy (your home, your cache folders, `/tmp`), read your secrets,
  use the network, Docker and ssh-agent, and reach services on your machine. It has no permission
  rules. Copy's promise is about your code only.
- **Sandbox** has the same wall as Copy, so it can do the same things, except what your rules
  refuse or hold.
- **Docker in Copy and Sandbox can write your folder.** A turn can ask Docker to mount your project
  folder into a container and write to it there, without review or Apply, or mount AgentBus's data
  folder and read it. Docker is open in both by design.
- The known limits listed in the [README](README.md#known-limits).

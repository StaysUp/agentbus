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
- The known limits listed in the [README](README.md#known-limits), and the limits of the wall
  below.

## Limits of the wall

These are the deeper cases of the Copy and Sandbox wall. Each is known, and none is a
vulnerability. Sandbox's wall is the same as Copy's throughout.

### What a turn can read and reach

- **Copy does not hide your secrets.** Reads across your disk stay open, so `~/.aws`, `~/.ssh` and
  git credentials work as in your terminal, and a `.env` in a folder you read is visible. Only the
  agents' own login files and AgentBus's data folder are hidden, so Connect's sign-in is used and
  nothing in the wall reads AgentBus's own token. Docker runs outside the wall, so a container can
  read it, as it can write your folder. Sandbox reads what Copy reads.
- **Copy reaches services on your machine.** Loopback is open, so a program already running
  outside the wall (Docker, an OpenCode or other agent service) does what a turn asks of it. An
  OpenCode turn runs its own server inside the wall and never attaches to one already running.
- **MCP servers in your config load on every turn**, reviews included. On a Mac, a server that
  signs in with OAuth keeps its token in the Keychain, and macOS asks to let the session read it;
  deny it to keep that server off. What a server does is outside AgentBus's record.
- AgentBus has no file tools of its own: an agent reaches files through its CLI's built-in tools,
  which in a Copy or Sandbox session run inside the wall.

### What a turn can write

- **Copy can write outside the copy.** The wall keeps your project folders and AgentBus's data
  folder from being written, and srt keeps `.git/hooks`, `.git/config` and shell rc files in the
  copy from being written. Your home, your cache folders and `/tmp` can be written, and a program
  placed there runs later outside any wall. That includes a Node.js and srt found on PATH, which
  then build every later wall. The ones in `libexec/agentbus-tools` cannot be written from inside
  the wall. A command an agent hands to AgentBus (`run_command`) runs in a copy made from the
  session's, inside the same kind of wall.
- **Docker in Copy and Sandbox can write your folder.** Docker and ssh-agent are open in Copy by
  design. A turn can ask Docker to mount your project folder into a container and write to it
  there. That change reaches your folder without Review or Apply. In Sandbox, a Forbid rule on
  `docker` refuses the command; use a Direct session for Docker work you watch yourself. On Linux
  with bubblewrap older than 0.8, the runner closes Docker in Copy (the next entry).
- **On Linux with bubblewrap older than 0.8, Docker and ssh-agent are closed in Copy.** On Linux the
  wall is bubblewrap's user namespaces and srt's seccomp filter. With Unix sockets open srt leaves
  that filter out, and an older or setuid bubblewrap cannot stop a command from making a user
  namespace of its own and undoing the wall. The runner tests this when it starts. Where a
  namespace can be made, it closes Unix sockets in its Copy walls, and says so when it starts and
  in `GET /api/v0/runners`. Where that does not hold either, it runs no Copy turn. macOS is not
  affected.

### Which folders are protected

- **A folder you add is protected from the next turn on.** A Copy turn already running keeps the
  list of folders it started with, so it can still write a folder added after it started.
- **Another session's copy or home made while a turn runs is not protected from that turn.** A Copy
  turn keeps the list of copies and homes it started with. A copy's changes still reach your folder
  only through that session's review and Apply.
- **A folder whose path holds `*`, `?`, `[` or `]` stops Copy turns on that machine.** srt reads
  such a path as a pattern, which would not cover the folder, so the wall refuses to start while
  the folder is registered.
- **A copy made by AgentBus 0.6.7 or earlier takes no more Copy turns.** Copies, session homes and
  the API client live beside the data folder (`~/.local/share/agentbus-copies`), so the wall hides
  and denies the data folder whole. An older copy is inside it, so its next turn is refused: close
  that session and start a new one.
- **A copy of a git worktree** (a folder whose `.git` is a file pointing at another repository) has
  no repository: git commands see none, and so do reviewers that read a git diff, such as
  CodeRabbit. The copy leaves that link out on purpose, so nothing in it can reach your repository.
  Use a normal clone of the repository for now.

### Permission rules in Sandbox

- **Ask works for plain commands** such as `git push origin main`. A Claude Code command chained
  with `;` or `&&`, or started with environment variables, is checked by Claude Code's own rules
  too, which can block it even after you allow it. AgentBus runs every command and tool call through
  one rules list, by name; the vendor's own rules still apply on top.

### How a copy is made

- A Copy's folder is cloned copy-on-write where the disk supports it, so a big `node_modules`
  costs nothing to copy: a clone on APFS, a reflink on xfs or btrfs. On ext4 a copy is a full copy.
- **On Ubuntu 24.04 and later, AppArmor allows user namespaces only to a program with a profile**,
  so the Copy wall needs one. Without it, Copy makes a full copy of the folder for each session,
  the slow path, and `agentbus up` says so in one line with the command that lifts it. The install
  script offers the profile when it installs into a folder only root can change:
  `curl -fsSL https://raw.githubusercontent.com/staysup/agentbus/main/install.sh | sudo AGENTBUS_INSTALL_DIR=/usr/local/bin sh`.
  The profile is `packaging/apparmor/agentbus`, also in each release archive. The fallback is
  `sudo sysctl kernel.apparmor_restrict_unprivileged_userns=0`, which turns the rule off for every
  program, so the profile is the better choice.

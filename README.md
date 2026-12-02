<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/agentbus-logo-dark.svg">
  <img alt="AgentBus" src="assets/agentbus-logo-light.svg" width="360">
</picture>

**Control every AI agent in a single place.**

[![GitHub stars](https://img.shields.io/github/stars/staysup/agentbus?style=flat)](https://github.com/staysup/agentbus/stargazers)
[![Latest release](https://img.shields.io/github/v/release/staysup/agentbus)](https://github.com/staysup/agentbus/releases)
[![CI](https://github.com/StaysUp/agentbus/actions/workflows/ci.yml/badge.svg)](https://github.com/StaysUp/agentbus/actions/workflows/ci.yml)

[Quickstart](#quickstart) &nbsp;&bull;&nbsp; [Demo](https://github.com/StaysUp/agentbus/releases/tag/v0.6.10) &nbsp;&bull;&nbsp; [Docs](#docs) &nbsp;&bull;&nbsp; [Cockpit](https://github.com/StaysUp/agentbus-cockpit) &nbsp;&bull;&nbsp; [Releases](https://github.com/staysup/agentbus/releases)

</div>

How it fits together: architecture.png

![How AgentBus fits together](architecture.png)

[![AgentBus 0.6.10: Claude Code builds a change in a copy of your folder, CodeRabbit reviews it, and the change waits in Changes until you Apply. Click to watch the 1-minute demo.](assets/cockpit-0610.png)](https://github.com/StaysUp/agentbus/releases/tag/v0.6.10)

AgentBus sits between your coding agents and every model vendor. It runs the agents you already
have (Claude Code, Codex, Antigravity, OpenCode, the Gemini CLI or any OpenRouter model) and tracks
every step.

- **Your agents work together.** Claude can ask Codex, or any agent from any vendor, to answer a
  question, take on a task or check its work. The answer comes back into the same session.
- **You see every model call**, and what it cost: exactly what each model was sent, piece by piece,
  and what it answered.
- **Copy protects your code; Sandbox adds your rules.** Sandbox runs in Copy's srt wall with your
  permission rules on. Copy and Direct apply no rules, so subagents run there. A Copy session works
  in its own copy of your folder. The agent's own writes reach your folder only when you review the
  changes and apply them. Several sessions can work on the same code at once. A Direct session
  works in your folder itself, like your terminal.
- **Everything stays on your machine.** Your sessions, every model call and reply, and your sign-ins
  and keys are kept in AgentBus's data folder on your machine.

## Install

You need macOS or Linux, and `claude`, `codex`, `agy`, `opencode` or `gemini` installed. Use **one**
of these:

**Install script** (puts the binary in `~/.local/bin`):

```sh
curl -fsSL https://raw.githubusercontent.com/staysup/agentbus/main/install.sh | sh
```

**Homebrew** (macOS or Linux):

```sh
brew install staysup/tap/agentbus
```

**From source** (Go 1.27.1 or later):

```sh
go install github.com/staysup/agentbus/cmd/agentbus@latest
```

A source build serves the API only, with no cockpit; `agentbus up` then prints the one command that adds it.

The install script takes `AGENTBUS_INSTALL_DIR` (another folder) and `AGENTBUS_VERSION` (another
release). Check the install with `agentbus version`. If `~/.local/bin` is not on your PATH, the
script prints the exact line to add for your shell (zsh, bash or fish); it never edits a profile.

### Upgrading

Install again the way you installed, then restart `agentbus up`:

- **Install script:** run the same `curl ... | sh` line. It replaces the binary.
- **Homebrew:** `brew upgrade staysup/tap/agentbus`.

Your data folder, sessions and settings stay as they are. If you run runners on other machines,
upgrade them too: control refuses a runner on an older protocol.

## Quickstart

A first run, from nothing to two vendors talking about the same work. You need `claude` and `codex`
installed, and a Claude and a ChatGPT subscription.

1. **Start AgentBus.**

   ```sh
   agentbus up -open
   ```

   It prints a sign-in link, `http://127.0.0.1:8787/?t=…`, and with `-open` opens it in your
   browser. Without `-open` it only prints the link. The cockpit comes with
   `agentbus up`: nothing else to install. The link works once, for 10 minutes. The link expired,
   or you closed the browser? Run `agentbus open` in another terminal. It prints a new link for
   the running `agentbus up` and opens it in your browser, with no restart. It finds `up` by the
   address `up` recorded in the data folder, and sends the token to this machine only (`-print`
   only prints the link).

   Or paste your token on the connect screen instead. The token is the file
   `token` in the data folder that `agentbus up` prints when it starts (`$AGENTBUS_HOME`, by default
   `~/.local/share/agentbus`). Copy it
   without showing it: `pbcopy < ~/.local/share/agentbus/token` on a Mac, or
   `xclip -sel c < ~/.local/share/agentbus/token` on Linux. Anyone with the token controls your
   agents, so keep it to yourself.

2. **Add your agents.** A new AgentBus starts with no agents. Press **+ Agent** at the top of the
   Agents column, pick Claude Code, and press **Create agent**. Do the same for Codex.

3. **Connect your subscriptions.** Open **Settings** (at the foot of the Agents column), then
   **Subscriptions**. Press **Connect** next to Claude Code and sign in as it asks. Do the same for
   Codex. You do this once.

4. **Ask Claude something.** Press **+ Session**, pick Claude Code, type the path of a project
   folder and press **Start**. Then send a first message such as "what does this project do?".

5. **Ask Codex about it.** In the same session, switch the agent beside Send to Codex, and send
   "what do you think about the answer above?". Codex reads Claude's answer and gives its own.

Every turn and every model call is now in the record, with its cost.
By default (`-replay`), `agentbus up`, `server` and `runner` continue Claude and Codex sessions by sending the earlier turns' history through the gateway. Pass `-replay=false` when you want to use the vendor's own session resume instead. AgentBus keeps that history within a budget by itself (40% of the model's window by default, `budget` in `/api/v0/settings/compaction`): older turns' long tool output becomes stubs the agent can fetch back, and the oldest turns become a short summary, while the record keeps every byte.

### Sign-ins and keys

Every turn uses the sign-in you connect in Settings. This one path, **Connect**, is used in every
mode. Your tool's own sign-in on this machine (`~/.claude`, `~/.codex`) is not touched: AgentBus
gives the agent a stand-in and swaps in the real token at the gateway, so recording is never
bypassed. A turn whose tool is not connected is refused with "connect your claude subscription in
Settings".

On `agentbus up`, a turn runs in your real home, so the rest of your setup comes along: your
`CLAUDE.md`, hooks, plugins, skills, and logins such as `gh`, `aws`, `ssh` and `gitconfig`. Only the
vendor sign-in goes through Connect.

An agent can also use an API key instead of a subscription. Paste the key once in Settings,
Subscriptions: an OpenRouter key for any OpenRouter model, or the vendor's own key (Anthropic for
Claude Code, OpenAI for Codex, Gemini for Antigravity and the Gemini CLI). AgentBus keeps it, adds it
only to that vendor's model calls, and never shows it again or gives it to an agent. **Replace** and
**Remove** change it.

An agent reaches its model in one of three ways, its **access**:

- `subscription`: the subscription connected in Settings. The model is optional.
- `openrouter`: an OpenRouter key. The model is required and is written in OpenRouter's naming.
- `api`: the vendor's own API key set in Settings (Anthropic for Claude Code, OpenAI for Codex, Gemini
  for Antigravity and the Gemini CLI). The model is optional.

OpenCode 2 or later (`curl -fsSL https://opencode.ai/v2/install | bash`) runs on an OpenRouter key (`openrouter`) or an xAI key; its own sign-in is not used yet.
The Gemini CLI (`npm install -g @google/gemini-cli`) runs on `api` only, with the same Gemini API key as Antigravity.

### Use any model

Claude Code can run on any model OpenRouter offers: the agent still runs Claude Code, but the model
behind it changes. From an empty AgentBus:

1. **Add an OpenRouter key.** Open **Settings**, **Subscriptions**, and paste your OpenRouter key
   once. AgentBus keeps it and adds it only to OpenRouter model calls.
2. **Add a Claude Code agent.** Press **+ Agent**, pick Claude Code, name it, set access to
   `openrouter` and model to an id in OpenRouter's naming, such as `openai/gpt-oss-120b` (GPT) or
   `deepseek/deepseek-v4.1-flash` (DeepSeek), then press **Create agent**. `openrouter` needs a model.
3. **Start a session.** Press **+ Session**, pick the agent, type your project folder and press
   **Start**. Then send a first message such as "what does this project do?".
4. **Have another model check it.** Add a second Claude Code agent the same way with a different
   model id. In the same session, switch the agent beside Send to it and send "check the work
   above". Its reply comes back into the session, as Codex's does in the Quickstart.

Claude Code's tools are tuned for Claude, so other models may behave differently; give clear steps
and read what they reply.

## How a session runs: Direct, Copy, Sandbox

When you start a session you pick how it runs. The choice is remembered.

**Copy protects your code.** Sandbox runs in Copy's srt wall with your permission rules on. Copy
and Direct apply no rules, so subagents run there. A Codex Sandbox turn whose rules forbid edits is
refused at its start.

| | Direct | Copy (default) | Sandbox |
|---|---|---|---|
| Works in | your folder | its own copy | its own copy |
| Wall around the agent | none | srt | srt |
| Writes | anywhere | anywhere except your project folders and AgentBus's data folder | as Copy |
| Network | open | open | open, as Copy |
| Docker, ssh-agent | open | open | open, as Copy |
| Home | yours | yours, with your setup | as Copy |
| Secrets | readable | readable | readable, as Copy |
| Permission rules | none | none | all of them |
| The agent's writes reach your folder | at once | only through Review and Apply (Docker is a way past it) | as Copy |

- **Direct.** The session works in your folder itself, like your terminal. There is no wall and
  there are no rules.
- **Copy (default).** The session works in its own copy of your folder. Copy protects your code:
  the agent's own writes reach your folder only through Review and Apply. Docker is open, so a
  container can still write your folder; [Known limits](#known-limits) says how. The whole agent runs inside one wall that AgentBus
  builds with srt, the same for every agent: its commands, hooks, MCP servers and file tools. The
  wall refuses writes to your project folders and to AgentBus's data folder. Anywhere else can be
  written, so Copy does not protect your machine. Package and build caches go to the session's own
  folder by default, and closing the session removes them. Reads stay open, but for AgentBus's data
  folder: its token, sign-ins and record are hidden. The network, Docker
  and ssh-agent work as normal. Copy has no permission rules, so nothing waits for you. A runner
  needs srt for Copy. The release tarball and Homebrew bring AgentBus's own tools, pinned, in
  `libexec/agentbus-tools` beside `agentbus`: srt and the Node.js it runs on, the git a copy keeps
  its checkpoints with, and on Linux bwrap, socat and ripgrep. You install none of them. On Linux
  they need glibc; on musl (Alpine) Copy is refused. The shipped git needs glibc 2.34 or later;
  on an older system (Debian 11, Ubuntu 20.04, RHEL 8) the runner uses the git on PATH. A source build or `go install` still needs
  srt on PATH, on Node.js 22.12 or later (and on Linux bwrap, socat and ripgrep), until it fetches
  the tools itself.
  Several sessions can work on the same code without stepping on each other.
- **Sandbox.** Copy, with your permission rules on. It runs in the same srt wall as Copy, so it
  writes, reads and reaches the network as Copy does. Allow, Ask and Forbid in Settings decide every
  command and tool the agent asks for, so a call can wait for you or be refused (see
  [Settings](#settings)). The default Forbid on `tool:subagent` applies here only. Each agent's own
  permission checks stay on. A Codex Sandbox turn whose rules forbid edits is refused at its start,
  since Codex's only edit check is its own sandbox, which cannot start inside the wall. A runner
  needs srt for Sandbox, as for Copy. Through the API it is `"mode":"sandbox"` on
  `POST /api/v0/workspaces`. Still to come in Sandbox: hidden secrets, a home of its own, a
  network allow-list, Docker and ssh-agent closed, and git push held until Apply.

A Copy or Sandbox session brings your setup in read only, leaving out the agents' own login files
so Connect's sign-in is used.

### What each agent gets

| | Claude Code | Codex | OpenCode | Antigravity (agy) | Gemini CLI | Shell |
|---|---|---|---|---|---|---|
| Sign-in | Claude subscription, or an Anthropic API key | ChatGPT sign-in, or an OpenAI API key | OpenRouter or xAI key (its own sign-in: not yet) | a Gemini API key; its Google sign-in does not work yet on macOS (kept in the Keychain) | a Gemini API key, the same as Antigravity's (its Google sign-in: not yet) | none: it runs no model |
| Copy: AgentBus's wall around the whole turn | yes, checked live | yes, checked live | yes, checked live | yes, but not measured live: agy cannot sign in on macOS yet | yes, with its own sandbox off; not measured live yet | yes: run_command's in a fork of the asker's copy, a "!" line in the session's own copy |
| Sandbox: the permission rules apply | all | all | all | tool and API rules; shell forbid rules are refused, since the gateway cannot read Gemini's format | tool and API rules, and allow; shell forbid and ask rules are refused, since the gateway cannot read Gemini's format | command rules for run_command; none for a "!" line (the mode's wall still holds) |
| Every model call recorded | yes | yes | yes | yes | yes, as agy's; not measured live yet | no model calls |
| AgentBus builds each turn's history (own replay) | yes | yes | yes | no: the vendor's own resume | no: the vendor's own resume | not needed |
| A note reaches a running turn | yes | yes | yes | at the next turn's start | at the next turn's start | no |
| Can ask other agents, review, run_command | yes | yes | yes | yes | yes | no |
| Can be the reviewer (review_turn) | yes | yes | yes | yes | yes | no: it has no model to read a turn |
| Known limits | chained commands can be blocked by its own rules in Sandbox; its Chrome browser does not run | a Sandbox turn whose rules forbid edits is refused | gets no instructions or AgentBus tools; a turn with forbidden or asked commands is refused | gets no instructions; a turn with forbidden commands is refused | gets no instructions or AgentBus tools; a Sandbox turn with forbidden or asked commands is refused; it cannot turn off its own subagents | runs one command line; an agent starts one with run_command, you with a "!" line |

### Review, apply, discard

A Copy or Sandbox session's **workspace** holds its copy, and its file changes are held for you. Open the
session, read what each turn changed, and ask another model to check it with **Review**, right next
to Apply. Then **Apply** writes the changes into your folder, or **Discard** drops the copy. What a
turn's commands did outside the copy is shown in the turn view; it is not undone.

## Settings

Settings apply from the next turn: the rules on the Sandbox tab to Sandbox sessions only, the rest to
every session. Change them on the cockpit's Settings page, or
through the API (`/api/v0/settings/permissions` and `/api/v0/settings/instructions`; the keys and
their defaults are in `/docs`, under Settings).

- **Sandbox** (the cockpit's tab; `permissions` in the API): whether an agent may apply its own changes (off by default; you always may), then
  rules by name, over **Commands** and **Tools**, which apply in Sandbox sessions only. **Allow** runs without asking, **Ask** holds the
  call, and **Forbid** never runs it. By default Allow holds `*` (every command) and `tool:*` (every
  tool) and Forbid holds `tool:subagent`, so everything runs except starting subagents; narrow the
  lists to hold or refuse what you choose. A command or tool on none of the lists is held for a
  person. Starting subagents and editing files are tools too (`subagent`, `edit`), so they are ruled
  like any other. On **Ask** the call is held for up to 60 seconds while a card above the message box
  waits for you: **Allow once** runs it in the same turn, **Always allow** runs it and allows it from
  then on, and **Refuse** or no answer in time returns a plain refusal. Forbid wins over Ask, Ask over
  Allow. These rules apply in Sandbox sessions; Direct and Copy have none. Agents reach the
  record, and apply and stop a turn, through `agentbus-api`.
- **Limits:** how much work one message may cause: how deep agents may ask each other, how many
  turns, and the cost; and how many turns agents start may run at once (see [Limits](#limits)).

Whether a session runs Direct, Copy or Sandbox is a per-session choice in **New Session**, not a
global setting; see [How a session runs](#how-a-session-runs-direct-copy-sandbox). The permission
rules apply in Sandbox sessions only; Direct and Copy sessions have none. A Copy's folder is
cloned copy-on-write where the disk supports it, so a big `node_modules` costs nothing to copy.

## Limits

Turns you send start at once. They wait only for a turn already running in their workspace (one
copy runs one turn at a time) and for their own session's earlier turns. They never wait for work
agents asked for that has not started yet, even in the same workspace: your message goes ahead of it.

Turns agents start are **delegated** work: a turn an agent asks for (`ask_agent`, a review it
starts, a turn it sends with `agentbus-api`), in any session, your own included, and a reply
AgentBus delivers into a session an agent started. Who asked decides it, not where the turn runs. One runner runs at most
**8** of them at once. More wait in the queue, oldest first, and start as places free up. A reply
delivered into your own session counts as yours.

The number is `[limits] max_delegated_at_once` in the settings
(`/api/v0/settings/permissions`), 1 to 64. A change holds for the next turn a runner takes, with no
restart. The Runners page shows how it stands, such as "8 at once, 5 busy, 2 waiting"
(`delegated` in `GET /api/v0/runners`). A runner on another machine can set its own lower ceiling
with `agentbus runner -capacity N`.

## Known limits

- Ask, in a Sandbox session, works for plain commands such as `git push origin main`. A Claude Code command chained with `;`
  or `&&`, or started with environment variables, is checked by Claude Code's own rules too, which
  can block it even after you allow it. AgentBus runs every command and tool call through one rules
  list, by name; the vendor's own rules still apply on top.
- On Ubuntu 24.04 and later, AppArmor allows user namespaces only to a program with a profile, so
  the Copy wall needs one. Without it, Copy makes a full copy of the folder for each session, the
  slow path, and `agentbus up` says so in one line with the command that lifts it. The install
  script offers the profile when it installs into a folder only root can change:
  `curl -fsSL https://raw.githubusercontent.com/staysup/agentbus/main/install.sh | sudo AGENTBUS_INSTALL_DIR=/usr/local/bin sh`.
  The profile is `packaging/apparmor/agentbus`, also in each release archive. The fallback is
  `sudo sysctl kernel.apparmor_restrict_unprivileged_userns=0`, which turns the rule off for every
  program, so the profile is the better choice.
- In a copy of a git worktree (a folder whose `.git` is a file pointing at another repository), git
  commands see no repository, and so do reviewers that read a git diff, such as CodeRabbit. The copy
  leaves that link out on purpose, so nothing in it can reach your repository. Use a normal clone of
  the repository for now.
- **Copy does not hide your secrets.** Reads across your disk stay open, so `~/.aws`, `~/.ssh` and
  git credentials work as in your terminal, and a `.env` in a folder you read is visible. Only the
  agents' own login files and AgentBus's data folder are hidden, so Connect's sign-in is used and
  nothing in the wall reads AgentBus's own token. Docker runs outside the wall, so a container can
  read it, as it can write your folder. Sandbox reads what Copy reads.
- **Copy can write outside the copy.** The wall keeps your project folders and AgentBus's data
  folder from being written, and srt keeps `.git/hooks`, `.git/config` and shell rc files in the
  copy from being written. Your home, your cache folders and `/tmp` can be written, and a program
  placed there runs later outside any wall. That includes a Node.js and srt found on PATH, which
  then build every later wall. The ones in `libexec/agentbus-tools` cannot be written from inside
  the wall. Sandbox's wall is the same as Copy's. A command an agent hands to AgentBus (`run_command`) runs in a copy
  made from the session's, inside the same kind of wall.
- **A copy made by AgentBus 0.6.7 or earlier takes no more Copy turns.** Copies, session homes and
  the API client live beside the data folder (`~/.local/share/agentbus-copies`), so the wall hides
  and denies the data folder whole. An older copy is inside it, so its next turn is refused: close
  that session and start a new one.
- **A folder you add is protected from the next turn on.** A Copy turn already running keeps the
  list of folders it started with, so it can still write a folder added after it started.
- **Another session's copy or home made while a turn runs is not protected from that turn.** A Copy
  turn keeps the list of copies and homes it started with. A copy's changes still reach your folder
  only through that session's review and Apply. Sandbox's wall is the same as Copy's.
- **A folder whose path holds `*`, `?`, `[` or `]` stops Copy turns on that machine.** srt reads
  such a path as a pattern, which would not cover the folder, so the wall refuses to start while
  the folder is registered.
- **Docker in Copy and Sandbox can write your folder.** Docker and ssh-agent are open in Copy by
  design, and Sandbox's wall is the same. A turn can ask Docker to mount your project folder into a
  container and write to it there. That change reaches your folder without Review or Apply. In
  Sandbox, a Forbid rule on `docker` refuses the command; use a Direct session for Docker work you
  watch yourself. On Linux with bubblewrap older than 0.8, the runner closes Docker in Copy (the
  next entry).
- **On Linux with bubblewrap older than 0.8, Docker and ssh-agent are closed in Copy.** On Linux the
  wall is bubblewrap's user namespaces and srt's seccomp filter. With Unix sockets open srt leaves
  that filter out, and an older or setuid bubblewrap cannot stop a command from making a user
  namespace of its own and undoing the wall. The runner tests this when it starts. Where a
  namespace can be made, it closes Unix sockets in its Copy walls, and says so when it starts and
  in `GET /api/v0/runners`. Where that does not hold either, it runs no Copy turn. macOS is not
  affected.
- **Copy reaches services on your machine.** Loopback is open, so a program already running
  outside the wall (Docker, an OpenCode or other agent service) does what a turn asks of it. An
  OpenCode turn runs its own server inside the wall and never attaches to one already running.
- On ext4 a copy is a full copy. A clone (APFS) or a reflink (xfs, btrfs) is used where the disk can
  make one.
- AgentBus has no file tools of its own: an agent reaches files through its CLI's built-in tools,
  which in a Copy or Sandbox session run inside the wall.
- MCP servers in your config load on every turn, reviews included. On a Mac, a server that
  signs in with OAuth keeps its token in the Keychain, and macOS asks to let the session read it;
  deny it to keep that server off. What a server does is outside AgentBus's record.
- Claude's browser (Chrome) cannot run in AgentBus sessions: it needs the tool's own sign-in.
- Antigravity: use it with a Gemini API key (Settings, Subscriptions). Its Google sign-in does not
  work through AgentBus yet: before any work it checks your account with Google directly, outside
  AgentBus, and that check fails. It gets no instructions from AgentBus, a turn with forbidden
  commands set is refused on it, and it cannot turn off its own subagents.
- OpenCode runs on an OpenRouter or xAI key only; its own provider sign-ins are not used yet. It gets no
  instructions and no AgentBus tools from AgentBus (it reaches the API through `agentbus-api`), and
  its sessions continue by AgentBus's own replay. A turn with forbidden or asked commands set is refused on
  it, and a command on none of the lists is refused rather than held for you. In a folder below the
  root of a git repository it runs without edits, since OpenCode would edit the whole repository.
- The Gemini CLI runs on a Gemini API key only; its Google sign-in cannot be connected in Settings
  yet. It gets no instructions and no AgentBus tools from AgentBus (it reaches the API through
  `agentbus-api`), and its sessions continue by its own resume. In Copy and Sandbox it runs in
  AgentBus's wall with its own sandbox off; in Copy it approves every tool call
  (`--approval-mode yolo`). In Sandbox a turn with forbidden or asked commands set is refused on
  it, and a command on none of the lists is refused rather than held for you. It cannot turn off
  its own subagents. AgentBus writes the session home's
  `~/.gemini/settings.json` to select the API key, so Home files never copies that file, as it
  never copies a sign-in. In
  a folder that holds AgentBus's data folder it runs without edits.

## Launch check

`tools/launch-check.sh` installs AgentBus as a person would, starts `agentbus up`, and drives a
first session through the public API: a Copy turn, a Sandbox turn under a rule that forbids
edits, a review of the Copy turn by a second agent, and an Apply. It prints one PASS or FAIL line
per step and exits 0 only when every step passed.

```sh
sh tools/launch-check.sh            # install.sh, from the latest GitHub release
sh tools/launch-check.sh --brew     # Homebrew (staysup/tap), on macOS
sh tools/launch-check.sh --vm       # the same, inside the running Lima VM agentbus-dev
sh tools/launch-check.sh --real     # real agents: claude on your Claude subscription
```

Set `AGENTBUS_VERSION=0.6.10` (say) and the install step fails unless that build is the one
installed, by install.sh or by Homebrew.

It works in a scratch folder of its own: the install (install.sh's), its own `AGENTBUS_HOME`, the
project and the logs. Your data folder is never read. It stops what it started and fails the
`stop` step if any of it still runs. When every step passed it removes the scratch folder (keep it
with `--keep`); after a FAIL it keeps it and prints where. Homebrew's install stays installed.

Without `--real`, a fake `claude` stands in. It runs no model and needs no sign-in: it writes the
file its prompt names only when the flags AgentBus gave it let Claude Code edit. So the Sandbox
step checks what AgentBus tells the agent, and `--real` checks what Claude Code then does. With
`--real` the check connects your Claude subscription to its own data folder through the API: it
prints a link and asks for the code.

A run that ends early stops the turn it was waiting on before it stops `agentbus up`.

To check a local build with install.sh, put a release tarball and its `checksums.txt` in a folder
and point install.sh at it:

```sh
AGENTBUS_INSTALL_SH=$PWD/install.sh AGENTBUS_RELEASE_URL=file:///tmp/dist \
  AGENTBUS_VERSION=0.6.10-local sh tools/launch-check.sh
```

Copy and Sandbox need srt's wall, which cannot start inside another wall: run the check from your
own terminal, not from an agent's Copy or Sandbox turn.

## Docs

The running service describes its own API, without the token or the internet:

- `http://127.0.0.1:8787/docs`: the API reference, as a page.
- `http://127.0.0.1:8787/api/v0/openapi.json`: the same, as OpenAPI 3.1. It is the contract.
  Generate a client from it in any language.
- `http://127.0.0.1:8787/docs/llms.txt`: one short page for coding agents.

Running agents on more than one machine is described at `/api/v0/runner/openapi.json`. Third-party
code in the binary is listed in [THIRD_PARTY.md](THIRD_PARTY.md).

To contribute, see [CONTRIBUTING.md](CONTRIBUTING.md), the [ROADMAP.md](ROADMAP.md), and
[SECURITY.md](SECURITY.md) for reporting a vulnerability.

## License

Free to use, change and run, including inside your business. You can't sell it as a competing product or service. Each release becomes Apache 2.0 two years after it is published.

Licensed under the [Functional Source License](https://fsl.software) (FSL-1.1-ALv2). See [LICENSE](LICENSE).

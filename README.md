<!--
For people who edit this README. It is for the person who uses AgentBus:
what it does for them and how to start, in the fewest true words. Details live
in docs/ and the API reference, one link away. One header level. One command
per copy block. No section that only says "see elsewhere".
-->
<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/agentbus-logo-dark.svg">
  <img alt="AgentBus" src="assets/agentbus-logo-light.svg" width="360">
</picture>

**Control every AI agent in a single place.**

[![GitHub stars](https://img.shields.io/github/stars/staysup/agentbus?style=flat)](https://github.com/staysup/agentbus/stargazers)
[![Latest release](https://img.shields.io/github/v/release/staysup/agentbus)](https://github.com/staysup/agentbus/releases)
[![CI](https://github.com/StaysUp/agentbus/actions/workflows/ci.yml/badge.svg)](https://github.com/StaysUp/agentbus/actions/workflows/ci.yml)

[Quickstart](#quickstart) &nbsp;&bull;&nbsp; [Demo](https://github.com/StaysUp/agentbus/releases/tag/v0.6.16) &nbsp;&bull;&nbsp; [Docs](#docs) &nbsp;&bull;&nbsp; [Principles](DESIGN_PRINCIPLES.md) &nbsp;&bull;&nbsp; [Cockpit](https://github.com/StaysUp/agentbus-cockpit) &nbsp;&bull;&nbsp; [Releases](https://github.com/staysup/agentbus/releases)

</div>

This page is for you, the person who uses AgentBus. An agent, in a turn or outside with a key, reads `/docs/llms.txt`, a
script reads `/api/v0/openapi.json`, and anyone changing the code reads
[CONTRIBUTING.md](CONTRIBUTING.md).

[![AgentBus 0.6.16: a founder agent hires a team from one brief, Claude and Gemini build at the same time, Codex checks the work until it finds nothing, and the map shows who asked whom and what it cost. Click to watch the 90-second demo.](assets/founder-0616.png)](https://github.com/StaysUp/agentbus/releases/tag/v0.6.16)

AgentBus runs the coding agents you already have: Claude Code, Codex, Antigravity, OpenCode or any
OpenRouter model. It sits between them and the model vendors, and it records every step.

- **Your agents work together.** Claude can ask Codex, or any agent from any vendor, to answer a
  question, take on a task or check its work. The answer comes back into the same session. The
  map shows who asked whom, live.
- **Talk to a busy agent.** A message reaches it while it works, at its next step. You don't wait
  for the turn to end.
- **You see every model call** and what it cost: exactly what each model was sent, piece by piece,
  and what it answered.
- **Copy: the agent can only change its own copy; your code changes only through Apply.**
- **Everything stays on your machine.** Your sessions, every model call and reply, and your keys
  are kept in AgentBus's data folder on your machine. Each tool's login stays where the tool keeps
  it.

Want AgentBus hosted for your team? [Ask for early access](https://staysup.io/teams).

## Install

You need macOS or Linux, and `claude`, `codex`, `agy` or `opencode` installed. Use **one** of these:

**Install script** (puts the binary in `~/.local/bin`):

```sh
curl -fsSL https://raw.githubusercontent.com/staysup/agentbus/main/install.sh | sh
```

**Homebrew** (macOS or Linux). On Homebrew 7+, trust the formula first:

```sh
brew trust --formula staysup/tap/agentbus
```

```sh
brew install staysup/tap/agentbus
```

**From source** (Go 1.27.5 or later). A source build serves the API only; `agentbus up` then prints
the one command that adds the cockpit.

```sh
go install github.com/staysup/agentbus/cmd/agentbus@latest
```

Check the install with `agentbus version`. The script never edits your shell profile. If
`~/.local/bin` is not on your PATH, it prints the line to add for zsh, bash or fish. Set
`AGENTBUS_INSTALL_DIR` for another folder, or `AGENTBUS_VERSION` for another release.

## Quickstart

From nothing to two vendors talking about the same work. You need `claude` and `codex` installed,
and a Claude and a ChatGPT subscription.

1. **Start AgentBus.** Run `agentbus up -open`. It opens the cockpit in your browser. The cockpit
   comes with `agentbus up`: nothing else to install. If the link has expired, run
   `agentbus open`. Over SSH, forward the port first:
   `ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:8787:127.0.0.1:8787 <host>`, then open the printed
   link on your own machine.
2. **Add your agents.** A new AgentBus has no agents. Press **+ New** at the top of the Agents
   column, pick Claude Code, and press **Create agent**. Do the same for Codex.
3. **Log in to your tools.** If you have not yet, run `claude auth login` and `codex login` on
   this machine. AgentBus uses each tool's own login, so you do this once per machine. The
   Machines page shows whether each tool is logged in.
4. **Ask Claude something.** Press **+ New** at the top of the Sessions column, pick Claude Code,
   type the path of a project folder and press **Start**. Send a first message, such as "what
   does this project do?".
5. **Ask Codex about it.** In the same session, send "ask Codex what it thinks of your answer".
   Claude asks Codex, and Codex's answer comes back into the session.

Every turn and every model call is now in the record, with its cost.

## Where an agent works

**With no folder.** An agent and a prompt are enough to start work through the
API. The session gets a scratch folder on the machine that runs it. The scratch
goes when you archive the session.

**On a folder of yours.** The agent's mode says where its edits land. You choose
the mode when you make the agent, and you can change it later.

- **Direct** works in your folder itself, and its edits land there at once.
- **Copy** works in its own copy of your folder. Your code changes only through
  **Apply**. Several agents can work on the same code at once without stepping
  on each other.

**The box.** AgentBus runs the whole agent inside a wall. It can write where it
works, its own temp and cache folders, and its tool's own state files. Copy
protects your code, not your secrets: the agent reads what your terminal reads.
An agent saved with `box: none` runs with no wall, like your terminal, but never
in a copy. Use that only for an agent you trust fully.

[Modes and agents in detail](docs/MODES_AND_AGENTS.md) has the full table.

## Review and Apply

A Copy session holds its changes for you. Open the session, read what each turn changed,
and press **Review** to have another model check it. Then **Apply** writes the changes into your
folder, or **Discard** drops them.

## Agents can run AgentBus too

Everything the cockpit does goes through one API, and every agent gets it as a
tool. An agent can start work, ask other agents, have work reviewed, stop turns
and read the record. What an agent may do there is what the lines on its key
allow. A new Direct agent can manage agents, keys, secrets and machines as you
can. A new Copy agent cannot, and it applies nothing. No agent can archive a
session.

An assistant outside AgentBus can use it too. Give it a key and the tool server
(MCP), `http://127.0.0.1:8787/api/v0/mcp`, with the header `Authorization:
Bearer <key>`. `read_api` reads, and `call_api` makes any call. Both point it to
one guide, `/docs/llms.txt`. It also gets the tools of the integrations its key
may use, except those that run on a runner.

## Archive a session

Archive a session when its work is done. The sessions it opened by asking other
agents go with it. Their own files are removed: session homes, scratch and
copies, **with any work in a copy that was not applied**. A copy or scratch that
another open session uses stays. Your folder is not touched, and the history
stays.

## Logins and keys

- **Your tools' logins.** A turn on a subscription uses the tool's own login on the machine that
  runs it (`claude auth login`, `codex login`, or `agy`). The Machines page shows each login.
- **Vendor keys.** An agent can use an API key instead. Set it once as a secret:
  `PUT /api/v0/secrets/model/<name>` with `{"value": "..."}` and the header
  `If-None-Match: *`, where the name is `openrouter`, `anthropic`, `openai`,
  `gemini` or `xai`. To replace or remove it, send `If-Match: "<version>"`,
  in quotes, with the version `GET /api/v0/secrets` lists. With an OpenRouter key, Claude Code can run on any
  model OpenRouter offers.
- **AgentBus API keys,** for scripts and tools that call the API. The first `agentbus up` makes
  your first key and saves it in the data folder's `token` file. Make more with
  `POST /api/v0/keys`, revoke any with `DELETE /api/v0/keys/{id}`. Revoking a key also ends
  the keys and agents made below it. Turns it asked for still run. Anyone with a key controls your agents.
- **The sign-in link.** `agentbus up` prints a one-time link to the cockpit. For a new one, run
  `agentbus open`. It also gets you back in if you revoke every key.

Agents can also run on other machines (early): see `agentbus join --help`.

To keep a Linux runner running, a systemd user unit, in
`~/.config/systemd/user/agentbus-runner.service`. `ExecStart` is the command
`agentbus join` printed, with the full path of `agentbus`, and `PATH` names the
folders your agents' tools are in:

```ini
[Service]
Environment=PATH=%h/.local/bin:/usr/local/bin:/usr/bin:/bin
ExecStart=%h/.local/bin/agentbus runner -server https://your-control.example
Restart=on-failure
# The kernel may stop a turn's process for memory; keep the runner and the other turns.
OOMPolicy=continue

[Install]
WantedBy=default.target
```

Then `systemctl --user enable --now agentbus-runner`, and `loginctl enable-linger` so it runs
while you are logged out.

## Upgrading

Install again the way you installed, then restart `agentbus up`:

- **Install script:** run the same `curl ... | sh` line. It replaces the binary.
- **Homebrew:** `brew upgrade staysup/tap/agentbus`.

Your sessions and settings stay as they are. If you run runners on other
machines, upgrade them too. Control refuses a runner that is too old. Work with
no folder waits until a runner of 0.7.5 or later can take it.

From 0.7.3: stop agentbus when no turn runs, and run `upgrade074 ~/.local/share/agentbus` once, then
start again. The program comes with the release and copies your jobs database first. Read what it
prints: it says what stops applying and what an agent may do now that it could not. Until then the new
version does not start on that folder, and it prints the command to run.

From before 0.7.3: install 0.7.3 first and run its `upgrade073` on the folder, then upgrade from 0.7.3.

From before 0.7.1: each runner keeps its own folder, `~/.local/share/agentbus-runner` (or
`AGENTBUS_RUNNER_HOME`). `agentbus up` starts only once the machine's id and sign-in are moved there.
Without them, `agentbus runner` asks you to join again, and joining makes it a new machine.
Apply or close your open copies before you upgrade; the release notes give the steps.

From before [0.6.11](https://github.com/StaysUp/agentbus/releases/tag/v0.6.11): Connect is gone. Log in to your tools on each machine that runs plan turns.

## Known limits

- **Windows** is not supported yet.
- **Ubuntu 24.04 and later:** Without AgentBus's AppArmor profile, Copy is slow and the wall may not
  start, so turns in the box do not run. This install puts the profile in place:
  `curl -fsSL https://raw.githubusercontent.com/staysup/agentbus/main/install.sh | sudo AGENTBUS_INSTALL_DIR=/usr/local/bin sh`
- **Copy protects your code, not your secrets.** Agents read what your terminal reads:
  `~/.aws`, `~/.ssh`, git credentials, a `.env`.
- **In the box, a tool that writes outside its own folders is refused.** A cache
  or state folder AgentBus does not know yet fails with a refused write. Install
  plugins and tools from your own terminal.
- **On Linux, a copy made as an overlay has no Discard or Update yet.** Apply works.
- **Docker can write your folder from Copy.** That change skips Review and Apply. Use
  Direct for Docker work.
- **No command waits for you, and AgentBus refuses none by what it says.** The box limits what an
  agent can write. Lines on its key limit what it does through AgentBus.
- **OpenCode runs on an OpenRouter or xAI key, for now.** Its own login does not work through
  AgentBus yet.
- **A long Claude turn on Claude's own login, in the box, can stop with "OAuth access token
  has expired".** Claude may not be able to save a renewed sign-in from inside the wall. Run
  `claude auth login` in your own terminal, then ask again.
- **After an upgrade, new turns wait for the running ones.** The runner on the old build finishes
  the turns it is running, takes no new ones, then hands over to the new build. Upgrade when no
  long turn is running.

Every deeper case of the wall is in [SECURITY.md](SECURITY.md#limits-of-the-wall).

## Docs

The running service describes its own API, without the token or the internet:

- `http://127.0.0.1:8787/docs`: the API reference, as a page.
- `http://127.0.0.1:8787/api/v0/openapi.json`: the same, as OpenAPI 3.1. It is the contract.
  Generate a client from it in any language.
- `http://127.0.0.1:8787/docs/llms.txt`: the guide, one page for agents in a
  turn and for assistants outside with a key.

Where agents work, the box and what each agent gets:
[docs/MODES_AND_AGENTS.md](docs/MODES_AND_AGENTS.md).

Running agents on more than one machine is described at `/api/v0/runner/openapi.json`. Third-party
code in the binary is listed in [THIRD_PARTY.md](THIRD_PARTY.md).

To contribute, read [DESIGN_PRINCIPLES.md](DESIGN_PRINCIPLES.md) first, then
[CONTRIBUTING.md](CONTRIBUTING.md) and the [ROADMAP.md](ROADMAP.md). See [SECURITY.md](SECURITY.md)
for reporting a vulnerability.

## License

Free to use, change and run, including inside your business. You can't sell it as a competing product or service. Each release becomes Apache 2.0 two years after it is published.

Licensed under the [Functional Source License](https://fsl.software) (FSL-1.1-ALv2). See [LICENSE](LICENSE).

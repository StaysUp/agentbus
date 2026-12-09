<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/agentbus-logo-dark.svg">
  <img alt="AgentBus" src="assets/agentbus-logo-light.svg" width="360">
</picture>

**Control every AI agent in a single place.**

[![GitHub stars](https://img.shields.io/github/stars/staysup/agentbus?style=flat)](https://github.com/staysup/agentbus/stargazers)
[![Latest release](https://img.shields.io/github/v/release/staysup/agentbus)](https://github.com/staysup/agentbus/releases)
[![CI](https://github.com/StaysUp/agentbus/actions/workflows/ci.yml/badge.svg)](https://github.com/StaysUp/agentbus/actions/workflows/ci.yml)

[Quickstart](#quickstart) &nbsp;&bull;&nbsp; [Demo](https://github.com/StaysUp/agentbus/releases/tag/v0.6.10) &nbsp;&bull;&nbsp; [Docs](#docs) &nbsp;&bull;&nbsp; [Principles](DESIGN_PRINCIPLES.md) &nbsp;&bull;&nbsp; [Cockpit](https://github.com/StaysUp/agentbus-cockpit) &nbsp;&bull;&nbsp; [Releases](https://github.com/staysup/agentbus/releases)

</div>

[![AgentBus 0.6.10: Claude Code builds a change in a copy of your folder, CodeRabbit reviews it, and the change waits in Changes until you Apply. Click to watch the 1-minute demo.](assets/cockpit-0610.png)](https://github.com/StaysUp/agentbus/releases/tag/v0.6.10)

AgentBus runs the coding agents you already have: Claude Code, Codex, Antigravity, OpenCode or any
OpenRouter model. It sits between them and the model vendors, and it records every step.

- **Your agents work together.** Claude can ask Codex, or any agent from any vendor, to answer a
  question, take on a task or check its work. The answer comes back into the same session.
- **You see every model call** and what it cost: exactly what each model was sent, piece by piece,
  and what it answered.
- **Copy: the agent can only change its own copy; your code changes only through Apply.**
  Sandbox is Copy with your permission rules on.
- **Everything stays on your machine.** Your sessions, every model call and reply, and your keys
  are kept in AgentBus's data folder on your machine. Each tool's login stays where the tool keeps
  it.

Want AgentBus hosted for your team? [Ask for early access](https://staysup.io/teams).

## Install

You need macOS or Linux, and `claude`, `codex`, `agy` or `opencode` installed. Use **one** of these.

**Install script** (puts the binary in `~/.local/bin`):

```sh
curl -fsSL https://raw.githubusercontent.com/staysup/agentbus/main/install.sh | sh
```

**Homebrew** (macOS or Linux): `brew install staysup/tap/agentbus`

**From source** (Go 1.27.1 or later): `go install github.com/staysup/agentbus/cmd/agentbus@latest`.
A source build serves the API only, with no cockpit. `agentbus up` then prints the one command
that adds it.

Check the install with `agentbus version`. The script never edits your shell profile. If
`~/.local/bin` is not on your PATH, it prints the line to add for zsh, bash or fish. Set
`AGENTBUS_INSTALL_DIR` for another folder, or `AGENTBUS_VERSION` for another release.

## Quickstart

From nothing to two vendors talking about the same work. You need `claude` and `codex` installed,
and a Claude and a ChatGPT subscription.

1. **Start AgentBus.** Run `agentbus up -open`. It opens the cockpit in your browser. The cockpit
   comes with `agentbus up`: nothing else to install. If the link has expired, see
   [The sign-in link](#the-sign-in-link).
2. **Add your agents.** A new AgentBus has no agents. Press **+ Agent** at the top of the Agents
   column, pick Claude Code, and press **Create agent**. Do the same for Codex.
3. **Log in to your tools.** If you have not yet, run `claude auth login` and `codex login` on
   this machine. AgentBus uses each tool's own login, so you do this once per machine. The
   Machines page shows whether each tool is logged in.
4. **Ask Claude something.** Press **+ Session**, pick Claude Code, type the path of a project
   folder and press **Start**. Send a first message, such as "what does this project do?".
5. **Ask Codex about it.** In the same session, switch the agent beside Send to Codex. Send "what
   do you think about the answer above?". Codex reads Claude's answer and gives its own.

Every turn and every model call is now in the record, with its cost.

## Three modes: Direct, Copy, Sandbox

You pick a mode when you start a session. The choice is remembered.

- **Direct.** The session works in your folder itself, like your terminal. No wall, no rules.
- **Copy** (the default). The agent can only change its own copy; your code changes only through
  Apply. Several sessions can work on the same code at
  once. Copy has no permission rules, so nothing waits for you.
- **Sandbox.** Copy, with your permission rules on. Allow, Ask and Forbid in
  [Settings](#settings) decide every command and tool, so a call can wait for you or be refused.
  The rules guard against mistakes. They are not a security boundary: a program that runs other
  code can get past them. The wall and Apply are the boundary.

Copy keeps the agent's writes to its own copy. It does not hide your secrets: see
[Known limits](#known-limits).

| | Direct | Copy (default) | Sandbox |
|---|---|---|---|
| Works in | your folder | its own copy | its own copy |
| Wall around the agent | none | srt | srt |
| Writes | anywhere | its copy, its own temp folder, its caches, each agent's own state | as Copy |
| Network | open | open | open, as Copy |
| Docker, ssh-agent | open | open | open, as Copy |
| Home | yours | yours, with your setup | as Copy |
| Secrets | readable | readable | readable, as Copy |
| Permission rules | none | none | all of them |
| The agent's writes reach your folder | at once | only through Review and Apply (Docker is a way past it) | as Copy |

**The wall.** In Copy and Sandbox the whole agent runs inside one wall that AgentBus builds with
srt: its commands, hooks, MCP servers and file tools, the same for every agent. The agent writes
only its copy, its own temp folder (`$TMPDIR`; the shared `/tmp` is not writable), the session's
package and build caches, and each agent's own state. Everything else is refused, and on a Mac each
refused write is in the record. Closing the session removes the temp folder and the caches. The
wall hides AgentBus's data folder (its keys and record). Your setup comes in read only. A
turn on a tool's own login can read that tool's login, as the tool does in your terminal.

**Sandbox** keeps each agent's own permission checks on. In every mode each tool's own subagents
are off where the tool allows it (the table under What each agent gets); an agent asks another
with `ask_agent`. A Codex Sandbox turn whose rules
forbid edits is refused at its start: Codex's only edit check is its own sandbox, which cannot start
inside the wall. In the API it is `"mode":"sandbox"` on `POST /api/v0/workspaces`. Still to come:
hidden secrets, a home of its own, a network allow-list, Docker and ssh-agent closed, and git push
held until Apply.

**What Copy needs.** A runner needs srt for Copy and Sandbox. The release tarball and Homebrew ship
AgentBus's own tools, pinned, in `libexec/agentbus-tools` beside `agentbus`: srt, the Node.js it
runs on, the git a copy keeps its checkpoints with, and on Linux bwrap, socat and ripgrep. You
install none of them. On Linux they need glibc, so on musl (Alpine) Copy is refused. The shipped git
needs glibc 2.34 or later; on an older system (Debian 11, Ubuntu 20.04, RHEL 8) the runner uses the
git on PATH. A source build or `go install` needs srt on PATH, on Node.js 22.12 or later (on Linux
also bwrap, socat and ripgrep), until it fetches the tools itself.

### Review, apply, discard

A Copy or Sandbox session's **workspace** holds its copy, and its file changes are held for you. Open the
session, read what each turn changed, and ask another model to check it with **Review**, right next
to Apply. Then **Apply** writes the changes into your folder, or **Discard** drops the copy. What a
turn's commands did outside the copy is shown in the turn view; it is not undone.

### What each agent gets

| | Claude Code | Codex | OpenCode | Antigravity (agy) | Shell |
|---|---|---|---|---|---|
| Access | its own login (Claude subscription), or an Anthropic API key | its own login (ChatGPT), or an OpenAI API key | OpenRouter or xAI key (its own login: not yet) | its own login (Google), or a Gemini API key | none: it runs no model |
| Copy: AgentBus's wall around the whole turn | yes, checked live | yes, checked live | yes, checked live | yes, checked live on its own login | yes: run_command's in a fork of the asker's copy, a "!" line in the session's own copy |
| Sandbox: the permission rules apply | all | all | all | tool and API rules; shell Forbid and Ask rules are refused, since the gateway cannot read Gemini's format | command rules for run_command; none for a "!" line (the mode's wall still holds) |
| Every model call recorded | yes | yes | yes | yes | no model calls |
| AgentBus builds each turn's history (own replay) | yes | yes | yes | no: the vendor's own resume | not needed |
| A note reaches a running turn | yes | yes | yes | at the next turn's start | no |
| Can ask other agents, review, run_command | yes | yes | yes | yes | no |
| Can be the reviewer (review_turn) | yes | yes | yes | yes | no: it has no model to read a turn |
| Turned off by AgentBus | its own subagents and agent messaging: it asks with `ask_agent` | its own subagents, ChatGPT apps and plugins | its own subagents | nothing: it cannot turn off its own subagents | none |
| Known limits | chained commands can be blocked by its own rules in Sandbox; its Chrome browser does not run, since it needs the tool's own sign-in | a Sandbox turn whose rules forbid edits is refused | gets no instructions, only AgentBus's tools; a turn with forbidden or asked commands is refused; a command on no list is refused, not held; below a git repository's root it runs without edits, since OpenCode would edit the whole repository | gets no instructions, only AgentBus's tools; a turn with forbidden or asked commands is refused; it cannot turn off its own subagents | runs one command line; an agent starts one with run_command, you with a "!" line |

## Logins and keys

A turn on a subscription uses the tool's own login on the machine that runs it: run
`claude auth login` or `codex login` there once, or run `agy` and log in. The tool's calls still
go through AgentBus, so every call is recorded. The Machines page shows each tool's login on each
machine: Logged in, Not logged in, or Unknown. A turn on a machine where the tool is not logged in
ends with a sentence that says how to log in. The rest of your setup comes along, since the turn
runs in your real home: `CLAUDE.md`, hooks, plugins, skills, and logins such as `gh`, `aws`,
`ssh` and `gitconfig`.

An agent can use an API key instead. Paste it once in Settings, Keys: an OpenRouter key
for any OpenRouter model, or the vendor's own key (Anthropic for Claude Code, OpenAI for Codex,
Gemini for Antigravity). AgentBus adds it only to that vendor's model calls. It never shows it again
or gives it to an agent. **Replace** and **Remove** change it. An agent's **access** says which it
uses:

- `subscription`: the tool's own login on the machine that runs the turn. The model is optional.
- `openrouter`: an OpenRouter key. The model is required, in OpenRouter's naming.
- `api`: the vendor's own API key set in Settings. The model is optional.

OpenCode 2 or later (`curl -fsSL https://opencode.ai/v2/install | bash`) runs on an OpenRouter key
(`openrouter`) or an xAI key; its own sign-in is not used yet.

### Use any model

Claude Code can run on any model OpenRouter offers. The agent is still Claude Code; only the model
behind it changes. Add an OpenRouter key in Settings, Keys. Then add a Claude Code agent
with access `openrouter` and a model id in OpenRouter's naming, such as `openai/gpt-oss-120b` (GPT)
or `deepseek/deepseek-v4.1-flash` (DeepSeek). Start a session with it as in the Quickstart. To have
another model check the work, add a second such agent with another model id, switch to it beside
Send, and send "check the work above".

Claude Code's tools are tuned for Claude, so other models may behave differently. Give clear steps
and read what they reply.

### More machines

Agents can also run on other machines (early, lightly tested): start `agentbus up -listen 0.0.0.0`,
then see `agentbus join --help` on the other machine.

### The sign-in link

`agentbus up` prints a sign-in link, `http://127.0.0.1:8787/?t=…`, and `-open` also opens it. The
link works once, for 10 minutes. For a new one, run `agentbus open` in another terminal: it opens a
new link for the running `up`, with no restart (`-print` only prints it). It needs no key, so it
is also the way back in if you revoke every key. It asks `up` through a socket in the data
folder that only your OS user can open, so it works on the machine that runs `up` only.

### API keys

Scripts and tools call the API with an API key. The first `agentbus up` shows your first key once,
on the terminal. It is also in the file `token` in the data folder (`$AGENTBUS_HOME`, by default
`~/.local/share/agentbus`) until you remove it. Keep keys where you like: a password manager, the
Keychain, an environment variable. Make one key per tool with `POST /api/v0/keys`, and revoke any
key, the last one too, with `DELETE /api/v0/keys/{id}`. Anyone with a key controls your agents, so
keep keys to yourself. SECURITY.md says how to move the first key out of the data folder.

### Session history

AgentBus keeps each conversation's history within a budget of the model's window; the record keeps
every byte.

## Settings

Open **Settings** in the cockpit. Every setting describes itself there, and in the API reference
at `/docs` (see [Docs](#docs)).

## Upgrading

Install again the way you installed, then restart `agentbus up`:

- **Install script:** run the same `curl ... | sh` line. It replaces the binary.
- **Homebrew:** `brew upgrade staysup/tap/agentbus`.

Your data folder, sessions and settings stay as they are. If you run runners on other machines,
upgrade them too: control refuses a runner on an older protocol.

From before 0.6.11: Connect is gone. Log in to your tools on each machine that runs plan turns.
See [the 0.6.11 release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.11) for
the switch.

## Known limits

- **Windows** is not supported yet.
- **Ubuntu 24.04 and later:** Copy is slow until AgentBus's AppArmor profile is installed. This
  install puts it in place:
  `curl -fsSL https://raw.githubusercontent.com/staysup/agentbus/main/install.sh | sudo AGENTBUS_INSTALL_DIR=/usr/local/bin sh`
- **Copy protects your code, not your secrets.** Agents read what your terminal reads:
  `~/.aws`, `~/.ssh`, git credentials, a `.env`.
- **In Copy, a tool that writes outside its own folders is refused.** A cache or state folder
  AgentBus does not know yet fails with a refused write. Install plugins and tools from your own
  terminal.
- **On Linux, a copy made as an overlay has no Discard or Update yet.** Apply works.
- **Docker can write your folder from Copy and Sandbox.** That change skips Review and Apply. Use
  Direct for Docker work.
- **Forbid and Ask guard against mistakes, not a determined agent.** They read the command the
  agent writes. An interpreter with inline code, a shell reading a file, or an option that names a
  command can run what a rule names.
- **OpenCode runs on an OpenRouter or xAI key, for now.** Its own login does not work through
  AgentBus yet.
- **After an upgrade, new turns wait for the running ones.** The runner on the old build finishes
  the turns it is running, takes no new ones, then hands over to the new build. Upgrade when no
  long turn is running.

Every deeper case of the wall is in [SECURITY.md](SECURITY.md#limits-of-the-wall).

## Docs

The running service describes its own API, without the token or the internet:

- `http://127.0.0.1:8787/docs`: the API reference, as a page.
- `http://127.0.0.1:8787/api/v0/openapi.json`: the same, as OpenAPI 3.1. It is the contract.
  Generate a client from it in any language.
- `http://127.0.0.1:8787/docs/llms.txt`: one short page for coding agents.

Running agents on more than one machine is described at `/api/v0/runner/openapi.json`. Third-party
code in the binary is listed in [THIRD_PARTY.md](THIRD_PARTY.md).

To contribute, read [DESIGN_PRINCIPLES.md](DESIGN_PRINCIPLES.md) first, then
[CONTRIBUTING.md](CONTRIBUTING.md) and the [ROADMAP.md](ROADMAP.md). See [SECURITY.md](SECURITY.md)
for reporting a vulnerability.

## License

Free to use, change and run, including inside your business. You can't sell it as a competing product or service. Each release becomes Apache 2.0 two years after it is published.

Licensed under the [Functional Source License](https://fsl.software) (FSL-1.1-ALv2). See [LICENSE](LICENSE).

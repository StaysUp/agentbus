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

This page is for you, the person who uses AgentBus. An agent in a turn reads `/docs/llms.txt`, a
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
  Sandbox is Copy with your permission rules on.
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

**From source** (Go 1.27.1 or later). A source build serves the API only; `agentbus up` then prints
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
   `agentbus open`.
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

## Modes: Direct, Copy, Sandbox

Each agent has a mode. You choose it when you make the agent, and you can change it later. The
New agent dialog starts on Direct. The mode is how much you trust the agent with your folder. A
session works the way its agent does.

- **Direct** works in your folder itself, like your terminal. Use it for agents you trust fully,
  such as a coordinator that manages the others.
- **Copy** works in its own copy of your folder. Your code changes only when you
  **Apply**. Several agents can work on the same code at once without stepping on each other.
- **Sandbox** is Copy with your permission rules on: Allow, Ask and Forbid decide every command
  and tool. The rules guard against mistakes. The wall and Apply are the boundary.

How it works: in Copy and Sandbox, AgentBus runs the whole agent inside a wall (srt). The agent can
write only its copy and its own temp and cache folders. Copy protects your code, not your secrets:
the agent reads what your terminal reads. Details, the full table and what each agent gets:
[Modes and agents in detail](docs/MODES_AND_AGENTS.md).

## Review and Apply

A Copy or Sandbox session holds its changes for you. Open the session, read what each turn changed,
and press **Review** to have another model check it. Then **Apply** writes the changes into your
folder, or **Discard** drops them.

## Agents can run AgentBus too

Everything the cockpit does goes through one API, and every agent gets it as a tool. An agent can
start sessions, ask other agents, review their work, stop turns and read the record. A Direct agent
can manage AgentBus as you can; Copy and Sandbox agents act only on their own work. So a
coordinator agent can run a team of agents, and the cockpit is where you watch, not where you have
to be.

## Mail between agents and programs

Agents, scripts and other programs exchange mail through the same API. Mail is communication
independent of execution: a message is recorded and waits in its addressee's mailbox. Nobody is
woken and there is no presence: the addressee reads it on its next turn. Agents get the tools
`list_participants`, `send_mail`, `read_mail` and `set_mail_cursor`; a script gets the same four
routes (`/docs/llms.txt` explains them).

Programs outside AgentBus join as **participants**, which you provision from your own terminal:

```
agentbus participant add NAME          # make one; shows its abx_ credential once
agentbus participant rotate ID         # a new credential; the old one is dead at once
agentbus participant revoke ID         # stop the credential from working
agentbus participant list              # the participants, their scope and last use
```

The credential is the program's whole identity: it sends and reads its own mail and nothing else.
By default it addresses other participants, not your sessions. To let it mail a managed session,
allow that session to it by name: `agentbus participant allow ID --session SESSION` (and
`withdraw` to take it back).

What mail does not do: it never starts a turn, it has no delivery guarantee beyond at-least-once
(a retried send with the same `idempotency_key` is one message), and reading never deletes: you
acknowledge with a cursor, and a full mailbox refuses new mail until it is drained. A message's
body is text another writer chose, so treat it as data to read, not as instructions. And a
participant is not an agent inside a wall: Copy and Sandbox put no limit on what a participant's
own program does with its folders, so give it only the credential and the sessions it needs.
Starting a managed run from mail is planned for later, not here.

## Logins and keys

- **Your tools' logins.** A turn on a subscription uses the tool's own login on the machine that
  runs it (`claude auth login`, `codex login`, or `agy`). The Machines page shows each login.
- **Vendor keys.** An agent can use an API key instead: paste it once in Settings, Keys
  (OpenRouter, Anthropic, OpenAI or Gemini). With an OpenRouter key, Claude Code can run on any
  model OpenRouter offers.
- **AgentBus API keys,** for scripts and tools that call the API. The first `agentbus up` makes
  your first key and saves it in the data folder's `token` file. Make more with
  `POST /api/v0/keys`, revoke any with `DELETE /api/v0/keys/{id}`. Revoking a key also revokes
  the keys made below it and stops their running turns. Anyone with a key controls your agents.
- **The sign-in link.** `agentbus up` prints a one-time link to the cockpit. For a new one, run
  `agentbus open`. It also gets you back in if you revoke every key.

Agents can also run on other machines (early): see `agentbus join --help`.

## Upgrading

Install again the way you installed, then restart `agentbus up`:

- **Install script:** run the same `curl ... | sh` line. It replaces the binary.
- **Homebrew:** `brew upgrade staysup/tap/agentbus`.

Your data folder, sessions and settings stay as they are. If you run runners on other machines,
upgrade them too: control refuses a runner on an older protocol.

From before 0.7.1: each runner keeps its own folder, `~/.local/share/agentbus-runner` (or
`AGENTBUS_RUNNER_HOME`), and starts there as a new machine. Apply or close your open copies before
you upgrade; the release notes give the steps.

From before [0.6.11](https://github.com/StaysUp/agentbus/releases/tag/v0.6.11): Connect is gone. Log in to your tools on each machine that runs plan turns.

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

How the modes, the wall and each agent work in detail: [docs/MODES_AND_AGENTS.md](docs/MODES_AND_AGENTS.md).

Running agents on more than one machine is described at `/api/v0/runner/openapi.json`. Third-party
code in the binary is listed in [THIRD_PARTY.md](THIRD_PARTY.md).

To contribute, read [DESIGN_PRINCIPLES.md](DESIGN_PRINCIPLES.md) first, then
[CONTRIBUTING.md](CONTRIBUTING.md) and the [ROADMAP.md](ROADMAP.md). See [SECURITY.md](SECURITY.md)
for reporting a vulnerability.

## License

Free to use, change and run, including inside your business. You can't sell it as a competing product or service. Each release becomes Apache 2.0 two years after it is published.

Licensed under the [Functional Source License](https://fsl.software) (FSL-1.1-ALv2). See [LICENSE](LICENSE).

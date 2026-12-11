<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/agentbus-logo-dark.svg">
  <img alt="AgentBus" src="assets/agentbus-logo-light.svg" width="360">
</picture>

**Control every AI agent in a single place.**

[![GitHub stars](https://img.shields.io/github/stars/staysup/agentbus?style=flat)](https://github.com/staysup/agentbus/stargazers)
[![Latest release](https://img.shields.io/github/v/release/staysup/agentbus)](https://github.com/staysup/agentbus/releases)
[![CI](https://github.com/StaysUp/agentbus/actions/workflows/ci.yml/badge.svg)](https://github.com/StaysUp/agentbus/actions/workflows/ci.yml)

[Quickstart](#quickstart) &nbsp;&bull;&nbsp; [Demo](https://github.com/StaysUp/agentbus/releases/tag/v0.6.15) &nbsp;&bull;&nbsp; [Docs](#docs) &nbsp;&bull;&nbsp; [Principles](DESIGN_PRINCIPLES.md) &nbsp;&bull;&nbsp; [Cockpit](https://github.com/StaysUp/agentbus-cockpit) &nbsp;&bull;&nbsp; [Releases](https://github.com/staysup/agentbus/releases)

</div>

[![AgentBus 0.6.15: a CTO agent hands work to an engineer, a reviewer in a sandbox finds real bugs, and the map shows who asked whom, live. Click to watch the 1-minute demo.](assets/cockpit-0615.png)](https://github.com/StaysUp/agentbus/releases/tag/v0.6.15)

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

**Homebrew** (macOS or Linux):

```sh
brew install staysup/tap/agentbus
```

**From source** (Go 1.27.1 or later). A source build serves the API only; `agentbus up` then prints
the one command that adds the cockpit.

```sh
go install github.com/staysup/agentbus/cmd/agentbus@latest
```

**Docker** (runs as container from local git checkout):

> [!NOTE]
> Pass `--build` when running Docker Compose commands (or run `docker build -f docker/Dockerfile ...` first) on initial setup or after modifying Dockerfiles / dependency files (`go.mod`) to ensure images are updated.

- **Production container**:
  ```sh
  docker build -f docker/Dockerfile -t agentbus:latest .
  docker run -d --name agentbus -p 8787:8787 -v agentbus-data:/data agentbus:latest
  ```
- **Development container**:
  ```sh
  docker build -f docker/Dockerfile --target dev -t agentbus:dev .
  docker run -it --rm -p 8787:8787 -v agentbus-data:/data agentbus:dev
  ```
- **Docker Compose**:
  ```sh
  docker compose up --build -d
  ```

To read the initial API token from the container volume, run:
```sh
docker exec agentbus cat /data/token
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
can do this across your machine; a Copy or Sandbox agent only within its own work. Settings, saved
agents and approvals stay yours. So a coordinator agent can run a team of agents, and the cockpit is
where you watch, not where you have to be.

## Logins and keys

- **Your tools' logins.** A turn on a subscription uses the tool's own login on the machine that
  runs it (`claude auth login`, `codex login`, or `agy`). The Machines page shows each login.
- **Vendor keys.** An agent can use an API key instead: paste it once in Settings, Keys
  (OpenRouter, Anthropic, OpenAI or Gemini). With an OpenRouter key, Claude Code can run on any
  model OpenRouter offers.
- **AgentBus API keys,** for scripts and tools that call the API. The first `agentbus up` makes
  your first key and saves it in the data folder's `token` file. Make more with
  `POST /api/v0/keys`, revoke any with `DELETE /api/v0/keys/{id}`. Anyone with a key controls your
  agents.
- **The sign-in link.** `agentbus up` prints a one-time link to the cockpit. For a new one, run
  `agentbus open`. It also gets you back in if you revoke every key.

Agents can also run on other machines (early): see `agentbus join --help`.

## Upgrading

Install again the way you installed, then restart `agentbus up`:

- **Install script:** run the same `curl ... | sh` line. It replaces the binary.
- **Homebrew:** `brew upgrade staysup/tap/agentbus`.

Your data folder, sessions and settings stay as they are. If you run runners on other machines,
upgrade them too: control refuses a runner on an older protocol.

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

## Test

Run unit tests or the full gate locally or in Docker:

```sh
# Local test execution
make test
make gate

# Run tests in Docker dev container
docker run --rm -v $(pwd):/app -w /app agentbus:dev make test
docker run --rm -v $(pwd):/app -w /app agentbus:dev make gate

# Run tests via Docker Compose in agentbus repository
docker compose -f docker-compose.dev.yml run --build --rm agentbus make test
docker compose -f docker-compose.dev.yml run --build --rm agentbus make gate

# Or from agentbus-cockpit repository
docker compose -f docker-compose.dev.yml run --build --rm agentbus make test
```

## License

Free to use, change and run, including inside your business. You can't sell it as a competing product or service. Each release becomes Apache 2.0 two years after it is published.

Licensed under the [Functional Source License](https://fsl.software) (FSL-1.1-ALv2). See [LICENSE](LICENSE).

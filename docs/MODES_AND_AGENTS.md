# Modes and agents in detail

The README gives the short version. This page has the details: where an agent
works, what the wall allows, what each agent gets, logins and keys. How to start
and follow work through the API is in the guide, `/docs/llms.txt` on your
running service. The code and [SECURITY.md](../SECURITY.md) are the source.

## Work with no folder

A session needs no folder. Send an agent and a prompt, with an [API
key](#api-keys):

```sh
curl http://127.0.0.1:8787/api/v0/turns \
  -H "Authorization: Bearer $KEY" \
  -d '{"agent": "Writer", "prompt": "Draft a short welcome note."}'
```

The reply names the new session and its first turn.

- **It works in scratch:** a folder that a runner makes. The first free runner
  that has the agent's harness takes the turn, and the session stays on that
  runner.
- **There is no copy and nothing to apply.** The agent's mode plays no part.
- **An agent it asks works in the same scratch,** one turn at a time. A turn
  with no folder cannot ask for work on a folder.
- **The scratch is not storage.** It is removed once every session that works in
  it is archived.
- **The runner must be 0.7.5 or later.** Until one is, the turn waits.

To work on a folder, add `folder`, its name in `GET /api/v0/folders`.

## The two modes

Each agent has a mode. It says where the agent's edits land when it works on a
folder of yours, and nothing else. What the agent may do in AgentBus is up to
the lines on its key. You choose the mode when you make the agent, and you can
change it later. The New agent dialog starts on Direct. There is no default:
`POST /api/v0/agents` without `mode` is refused with 400. When you start a
session on a folder, a Copy agent works in a copy and a Direct agent in the
folder itself.

An agent can start from a package: a ready-made agent with a name, a role and a mode.
`GET /api/v0/packages?kind=agent` lists them, and
`POST /api/v0/agents {"from": {"package": "reviewer"}, "with": {"harness": "codex"}}` makes one.
Fields you send win over the package's. The package grants nothing: only who may make an agent
may make one from a package. A package can list the policy lines its role needs, under
`needs.policy`. The list shows them before you make the agent, and the agent's key gets them. Your
own key must hold each `allow` line. Send `policy` to use your own lines in place of the package's. A newer
package changes no key of an agent you already have.

A package can also say what a runner's machine must have, such as `codex`, and how to install it,
under `needs.runner`. The list shows whether each is there now. You can make the agent before it is:
the agent then shows `ready: false`, with the package's own words in `why`. Beside its `how`, a need
can have a `short` line for a screen and the `url` of the page where a person meets it. A name no
runner can report yet, such as `browseros`, always shows as missing. A harness the agent does not
run on is not counted. AgentBus installs nothing. A turn on a machine without the agent's program
ends failed, and says how to install it.

An agent's description is its role, up to 16 KiB. A Claude Code or
Codex turn is told the whole role. OpenCode and Antigravity turns get no instructions (see Known
limits below), so they do not get the role either.

- **Direct.** The session works in your folder itself. It runs in a wall too,
  round that folder, unless the agent asks for none: see [The box](#the-box). It
  may do what its own key may do. Each agent has one, made with it, and it takes
  nothing away unless you say so: a Direct agent can then manage AgentBus as you
  can, its saved agents, keys, secrets and machines included. One thing it never
  does: a turn cannot archive a session, whatever its key allows. To let it do
  less, narrow its key: send `policy` with `POST /api/v0/agents`, or change it
  later with `PATCH /api/v0/keys/{id}`. `GET /api/v0/keys` lists each agent's
  key by `agent`. For example,
  `{"forbid": [{"action": "permissions", "except": ["box"]}]}` keeps it from all
  of the above. The change holds from its next turn. Leave `except` out and it
  may not run without a wall either: if it asks for none, its turns then end
  failed.
- **Copy.** The agent can only change its own copy; your code changes only through
  Apply. Several sessions can work on the same code at
  once. A new Copy agent's key gets two lines: `forbid permissions` and `forbid applyWorkspace`. So
  it cannot change saved agents, keys, secrets or machines, and it cannot apply. The reply to
  `POST /api/v0/agents` shows them in `policy`. Send your own `policy`, or use a package that has one,
  and the key gets only that. A Copy agent can read, stop and rename other sessions, unless its key
  says no. It opens sessions in, updates, discards and closes only its own copy and the copies its
  session made.
- **Changing the mode.** From Direct to Copy, the key gets the two lines if it does not have them.
  Agents and keys made below that key lose the same. From Copy to Direct, the key keeps every line.
  Take them off with `PATCH /api/v0/keys/{id}`. The reply says so.

No tool call waits for you, in either mode, and AgentBus reads no command to allow or refuse it. The
box limits what a turn's commands can write. The lines on an agent's key limit what it does in
AgentBus and with your integrations. An agent saved as Sandbox by an older release is a Copy agent.

Copy keeps the agent's writes to its own copy. It does not hide your secrets: see
[Known limits](../README.md#known-limits).

| | Direct | Copy |
|---|---|---|
| Works in | your folder | its own copy |
| Wall around the agent | srt; none for an agent with `box: none` | srt |
| Writes | your folder, and the rest as Copy; anywhere with `box: none` | its copy, its own temp folder, its caches, each agent's own state |
| Network | open | open |
| Docker, ssh-agent | open | open |
| Home | yours | yours, with your setup |
| Secrets | readable | readable |
| The agent's writes reach your folder | at once | only through Review and Apply (Docker is a way past it) |
| On AgentBus | what its key allows: by default, changes to agents, keys, secrets and machines too, and apply | what its key allows: by default, no change of agents, keys, secrets or machines, and no apply |

## The box

Every turn runs in the box: a wall AgentBus builds around it. An agent may ask for none, with
`"box": "none"` in `POST /api/v0/agents` or `PUT /api/v0/agents/{id}`. `"box": ""` takes the ask
back.

- **Its key decides.** The key must allow `{"action": "box", "on": "Box::none"}`. Your root key
  does, and so does every key nobody narrowed. `forbid box`, `forbid permissions`, or an `allow` list
  without it takes it away. AgentBus reads the key as each turn starts. A running turn keeps what it
  started with.
- **A no ends the turn.** It ends failed, and its error names the key and the line. It never runs in
  the box instead.
- **A copy always has the box.** `box: none` holds in your folder itself and in
  a session with no folder. A turn that works in a copy may not ask such an
  agent to work with no folder. A Direct agent that works in a copy, asked from
  a Copy session say, is in the box there. When you save a Copy agent with
  `box: none`, AgentBus says that on a folder the box stays.
- **What an agent hands on.** A command (`run_command`), or a harness named by
  itself, such as `claude`, runs in the box when the turn that asked is in it. A
  saved agent runs as it is saved, whoever asks it. Your own "!" line runs with
  no wall, like your terminal, except in a copy.
- **Outside a copy, caches last one turn.** Package and build caches go in the
  turn's temp folder, so each turn starts with empty ones. In a copy they last
  as long as the copy.
- **Not over AgentBus's own folders.** A turn in a folder that holds AgentBus's data, such as your
  home, does not start in the box: the wall cannot keep it from writing there.
- **The runner must be up to date.** A runner of 0.7.3 or older has no wall for your folder itself. A
  turn that needs it there waits until you update the runner.

**The wall.** In the box the whole agent runs inside one wall that AgentBus
builds with srt: its commands, hooks, MCP servers and file tools, the same for
every agent. The agent writes only its copy (or, in Direct, your folder; or,
with no folder, the session's scratch), its own temp folder (`$TMPDIR`; the
shared `/tmp` is not writable), the session's package and build caches, and each
agent's own state. Everything else is refused, and on a Mac refused writes are
in the record, up to 20 a turn. The turn's temp folder goes when the turn ends.
The wall hides AgentBus's data folder (its keys and record). Your setup comes in
read only. A turn on a tool's own login can read that tool's login, as the tool
does in your terminal.

**In the box each tool's own checks are off.** AgentBus turns off Claude Code's,
Codex's, OpenCode's and Antigravity's own permission checks, and Claude Code's
and Codex's own sandbox: the wall is the limit. With no box, no tool asks before
a command either. Codex then keeps its own sandbox, which lets it write your
folder and temp folders only. On every turn each tool's own subagents are off
where the tool allows it (the table under What each agent gets); an agent asks
another with `ask_agent`.

**What the box needs.** A runner needs srt for every turn in the box. The
release tarball and Homebrew ship AgentBus's own tools, pinned, in
`libexec/agentbus-tools` beside `agentbus`: srt, the Node.js it runs on, the git
a copy keeps its checkpoints with, and on Linux bwrap, socat and ripgrep. You
install none of them. On Linux they need glibc, so on musl (Alpine) turns in the
box do not run. The shipped git needs glibc 2.34 or later; on an older system
(Debian 11, Ubuntu 20.04, RHEL 8) the runner uses the git on PATH. A source
build or `go install` needs srt on PATH, on Node.js 22.12 or later (on Linux
also bwrap, socat and ripgrep), until it fetches the tools itself.

## Review, apply, discard

A Copy session's **workspace** holds its copy, and its file changes are held for
you. Open the session, read what each turn changed, and ask another model to
check it with **Review**, right next to Apply. Then **Apply** writes the changes
into your folder, or **Discard** drops them. What a turn's commands did outside
the copy is shown in the turn view; it is not undone.

## Archive a session

`PATCH /api/v0/sessions/{id}` with `{"archived": true}` archives a session. Only
an API key may do it, never a turn.

- **The sessions it opened by asking go with it,** at any depth, and so do the
  commands it handed over. Turns already sent run first.
- **Their files are removed:** session homes, scratch and copies. Work in a copy
  that was not applied goes too, and nothing checks for it. Apply it first to
  keep it. A copy or scratch that another open session uses stays.
- **Your folder is not touched.** The history and the names stay.
- **A result does not bring a session back.** Work that ends after the archive
  is in the record only.

`{"archived": false}`, or a new message to it, brings back that one session. Its
files do not come back.

## What AgentBus adds to a turn

AgentBus tells a turn some things itself, such as a result it asked for or a
message you sent while it worked. Each starts with one line that says what it is
and who it is from, `AgentBus` or an agent:

```
[AgentBus notice: result, from agent Reviewer]
```

The kinds are `result`, `command result`, `retry`, `note` and `context`. The
guide says what each one means.

## What each agent gets

| | Claude Code | Codex | OpenCode | Antigravity (agy) | Shell |
|---|---|---|---|---|---|
| Access | its own login (Claude subscription), or an Anthropic API key | its own login (ChatGPT), or an OpenAI API key | OpenRouter or xAI key (its own login: not yet) | its own login (Google), or a Gemini API key | none: it runs no model |
| The box: AgentBus's wall around the whole turn | yes, checked live | yes, checked live | yes, checked live | yes, checked live on its own login | yes: run_command's in a copy made from the asker's, a "!" line in the session's own copy |
| Every model call recorded | yes | yes | yes | yes | no model calls |
| AgentBus builds each turn's history (own replay) | yes | yes | yes | no: the vendor's own resume | not needed |
| A note reaches a running turn | yes | yes | yes | at the next turn's start | no |
| Can ask other agents, review, run_command | yes | yes | yes | yes | no |
| Can be the reviewer (review_turn) | yes | yes | yes | yes | no: it has no model to read a turn |
| Turned off by AgentBus | its own subagents and agent messaging: it asks with `ask_agent` | its own subagents, ChatGPT apps and plugins | its own subagents | nothing: it cannot turn off its own subagents | none |
| Known limits | its Chrome browser does not run, since it needs the tool's own sign-in | does not run in the box in a folder that holds AgentBus's own data folder | gets no instructions, only AgentBus's tools; below a git repository's root it runs without edits, since OpenCode would edit the whole repository | gets no instructions, only AgentBus's tools; it cannot turn off its own subagents | runs one command line; an agent starts one with run_command, you with a "!" line |

## Logins and keys

A turn on a subscription uses the tool's own login on the machine that runs it: run
`claude auth login` or `codex login` there once, or run `agy` and log in. The tool's calls still
go through AgentBus, so every call is recorded. The Machines page shows each tool's login on each
machine: Logged in, Not logged in, or Unknown. A turn on a machine where the tool is not logged in
ends with a sentence that says how to log in. The rest of your setup comes along, since the turn
runs in your real home: `CLAUDE.md`, hooks, plugins, skills, and logins such as `gh`, `aws`,
`ssh` and `gitconfig`.

An agent made with `home: agent` can have a login of its own on a machine. `GET /api/v0/runners`
lists each agent home on each machine under `logins`: its path, whether it is signed in, and
`line`, the tool's own sign-in line for that home. Run that line on the machine, as you, such as:

```sh
env -u CODEX_ACCESS_TOKEN -u CODEX_API_KEY -u OPENAI_API_KEY CODEX_HOME=/path/to/home/.codex codex -c 'cli_auth_credentials_store="file"' login
env -u SSH_CONNECTION -u SSH_CLIENT -u SSH_TTY -u GEMINI_API_KEY -u GOOGLE_API_KEY ... HOME=/path/to/home DBUS_SESSION_BUS_ADDRESS=disabled: agy
```

It is the tool's own sign-in, unmodified, with its config folder set to the agent's home (for
Antigravity, `HOME`), started as the agent's turns there are: each `env -u` removes a variable
they run without, and each `NAME=value` is one they get, so the sign-in keeps the login where the
turns look: Antigravity stores its login another way when
it sees an SSH session. The tool keeps the login there and renews it itself. AgentBus never reads, copies or renews it. The
agent's turns on that machine then use it, and no key or token set in the runner's environment or
in a settings file. Until then a Claude Code or Codex agent uses your own login there; an Antigravity agent does not run. A turn that starts while you sign
in may fail; run it again. The agent's home never holds anything of your login, so signing it in
never touches yours. A Codex turn on your login runs with a Codex folder of its own for that turn,
removed when it ends: Codex's own files of that turn (its history, logs) are not kept, and the
next turn continues from AgentBus's record. An Antigravity agent with `home: agent` has no way to
your login: its turns run on its home's own login, so sign it in on each machine before its turns
can run. A link to your login that an earlier turn left in its home is removed.

Once its home has been read signed in, an agent never moves to your login on its own. If the tool
later reads that login signed out, the agent's turn ends and names the line to sign it in again.
`home` cannot be changed later: to use your own login again, create another agent and start a new
session with it. A login stays on the machine where it was signed in.

An agent can use an API key instead. Set it once as a secret: an OpenRouter key
(`model/openrouter`) for any OpenRouter model, or the vendor's own key (`model/anthropic` for Claude
Code, `model/openai` for Codex, `model/gemini` for Antigravity). Set it with
`PUT /api/v0/secrets/model/<name>`, the body `{"value": "..."}` and the header `If-None-Match: *`.
To replace it, or to remove it with `DELETE`, send `If-Match: "<version>"`, in quotes, with the
version `GET /api/v0/secrets` lists. AgentBus adds it only
to that vendor's model calls. It never shows it again or gives it to an agent. An agent's **access** says which it
uses:

- `subscription`: the tool's own login on the machine that runs the turn. The model is optional.
- `openrouter`: an OpenRouter key. The model is required, in OpenRouter's naming.
- `api`: the vendor's own API key, the secret `model/<name>`. The model is optional.

OpenCode 2 or later (`curl -fsSL https://opencode.ai/v2/install | bash`) runs on an OpenRouter key
(`openrouter`) or an xAI key; its own sign-in is not used yet.

## Use any model

Claude Code can run on any model OpenRouter offers. The agent is still Claude Code; only the model
behind it changes. Set an OpenRouter key (`model/openrouter`). Then add a Claude Code agent
with access `openrouter` and a model id in OpenRouter's naming, such as `openai/gpt-oss-120b` (GPT)
or `deepseek/deepseek-v4.1-flash` (DeepSeek). Start a session with it as in the Quickstart. To have
another model check the work, add a second such agent with another model id, and ask the first
agent to have it check the work.

Claude Code's tools are tuned for Claude, so other models may behave differently. Give clear steps
and read what they reply.

## More machines

Agents can also run on other machines (early, lightly tested): start `agentbus up -listen 0.0.0.0`,
then see `agentbus join --help` on the other machine.

## The sign-in link

`agentbus up` prints a sign-in link, `http://127.0.0.1:8787/?t=…`, and `-open` also opens it. The
link works once, for 10 minutes. For a new one, run `agentbus open` in another terminal: it opens a
new link for the running `up`, with no restart (`-print` only prints it). It needs no key, so it
is also the way back in if you revoke every key. It asks `up` through a socket in the data
folder that only your OS user can open, so it works on the machine that runs `up` only.

## API keys

Scripts and tools call the API with an API key. The first `agentbus up` shows your first key once,
on the terminal. It is also in the file `token` in the data folder (`$AGENTBUS_HOME`, by default
`~/.local/share/agentbus`) until you remove it. Keep keys where you like: a password manager, the
Keychain, an environment variable. Make one key per tool with `POST /api/v0/keys`, and revoke any
key, the last one too, with `DELETE /api/v0/keys/{id}`. Anyone with a key controls your agents, so
keep keys to yourself. SECURITY.md says how to move the first key out of the data folder.

Your first key is the root key. It holds everything. Every other key is made from a key and starts
with all that one may do. Its policy only takes away:

```json
{"name": "weekly report", "policy": {
  "allow":  [{"action": "read"}, {"action": "startTurn", "on": "Agent::Writer"}],
  "forbid": [{"action": "read", "on": "Session::s_private"}]}}
```

- **`allow` absent** keeps everything the key above holds. **`allow` with lines** keeps only those.
  **`allow: []`** keeps nothing.
- **`forbid`** takes away, and wins over `allow`.
- **`action`** is a level (`read`, `write`, `delete`, `send`, `permissions`) or one action, such as
  `startTurn`. **`on`** names what it is about, such as `Agent::Writer`. `*` in a name matches
  anything but `/`, and `**` matches anything. Agent names can hold a `/`, so write `Agent::**` for
  every agent.

**An integration is used by a line too.** The action is `use` on `Integration::github`. Each call is
also at a level: a clone or a fetch is `read`, a push or a new pull request is `write`. This keeps an
agent to reading GitHub:

```json
{"forbid": [{"action": "write", "on": "Integration::github"}]}
```

An integration such as `browseros` has its server on the runner's machine. The same lines decide it.
Only a turn can use it, since an API key alone runs on no machine.

A key with no such line uses every integration you add. No call waits for you.

You cannot hand down more than a key holds. A line that names something that does not exist yet is
kept, with a warning, and matches nothing until it does. Change a key's policy with
`PATCH /api/v0/keys/{id}` and the `version` you read. The key's next request follows it, and an
agent follows it from its next turn: a running turn keeps what it started with.

**To limit what an agent does,** write lines on its key. This one starts no other agent but Reviewer,
and applies nothing:

```json
{"forbid": [{"action": "startTurn", "on": "Agent::**", "except": ["Agent::Reviewer"]},
            {"action": "applyWorkspace"}]}
```

A refused call answers 403 and says which key and which line refused it. The record keeps it too.

**Every agent has a key of its own**, made with it. Its turns act with that key, whoever asked, and
what they make is below it. It has no value. To make an agent that may do less, send `policy` with
`POST /api/v0/agents`; to change it later, `PATCH` the key its `key_id` names. A Copy
agent makes no keys, unless you take `forbid permissions` off its key.

Revoking a key ends it and every key and agent made below it, from their next use.
`GET /api/v0/keys/{id}/made` lists them first. Apart from them it lists the turns that key asked for,
which go on, for you to stop. An agent whose key ended, or that you removed, takes no new turn: the
refusal names the key.

An assistant outside uses the same key with the tool server, `POST /api/v0/mcp`
(MCP over HTTP), and the header `Authorization: Bearer <key>`. It lists
`read_api`, which makes one GET and is marked read-only, `call_api`, which makes
any call, and the tools of the integrations the key may use, except those that
run on a runner. `ask_agent`, `run_command` and the like are for turns only.

## Following up with an agent

`ask_agent` opens a new session on the agent asked. To follow up, an agent names
that session (`session`). The message goes to the same agent, in the same place,
with its earlier work. If that agent is idle, the message is its next turn. If
it is working, the message may reach the running turn as a note. An agent may
continue a session its own session opened, or one below it, and no other.

## Session history

AgentBus keeps each conversation's history within a budget of the model's window; the record keeps
every byte.

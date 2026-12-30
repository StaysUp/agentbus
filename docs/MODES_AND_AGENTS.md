# Where agents work, in detail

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
- **An agent it asks gets an empty scratch of its own,** on the asker's
  machine, unless the ask sends `scratch` `asker`: then it works in the same
  scratch, one turn at a time. A turn with no folder cannot ask for work on a
  folder.
- **Git works in a scratch of its own.** When the first agent of a `scratch`
  `own` runs in the box, everything that runs in that scratch from then on runs
  in the box, your own commands too, and git works there as in any folder:
  clone, config, hooks, commit. An agent saved with `"box": "none"`, or changed
  to it, is refused there; ask it with `scratch` `own` for a scratch of its own.
  Every other scratch, and your folder, keep the wall's guard of `.git/hooks`
  and `.git/config`.
- **The scratch is not storage.** It is removed once every session that works in
  it is archived. If it goes missing from its machine before that, the session's
  next turn does not start, and says so and how to go on.

To work on a folder, add `folder`, its name in `GET /api/v0/folders`.

## Where an asked agent works

When a turn asks another agent with `ask_agent` and names no place, the asked
agent gets a new, empty scratch of its own, on the asker's machine. This holds
for a turn in a folder and for one in a scratch. The asked agent does not see
the asker's files, and it does not see work the asker has not pushed. To share
that work, the asker does one of three things:

- names the folder, with `folder`;
- shares its own scratch, with `scratch` `asker`;
- pushes a branch first, and names it in the prompt.

## On a folder of yours

An agent works in the folder itself, and its edits land there at once. A new
agent runs as you there, with no wall. One saved before 0.7.8 may still have the
box, a wall round that folder: see [The box](#the-box).

An agent's `mode` is `direct`, the one there is. Its package gives it, or you
send it with `POST /api/v0/agents`. It is set when the agent is made and never
changed.

What the agent may do in AgentBus is up to the lines on its key. Each agent has
one, made with it, and it takes nothing away unless you or its package say so. So
an agent can manage AgentBus as you can, its saved agents, keys, secrets and
machines included. One thing it never does: a turn cannot archive a session,
whatever its key allows. To let it do less, narrow its key: send `policy` with
`POST /api/v0/agents`, or change it later with `PATCH /api/v0/keys/{id}`. `GET
/api/v0/keys` lists each agent's key by `agent`. For example,
`{"forbid": [{"action": "permissions", "except": ["box"]}]}` keeps it from all of
the above. The change holds from its next turn. Leave `except` out and it may not
run without the box either: the turns of an agent that has none then end failed.
The reply to the change says whose, and what to add.

A command has no mode. To run one in a folder, make a workspace of mode `direct`
on it and run the command in a session there. Or send no folder: it runs in a
scratch.

No tool call waits for you, and AgentBus reads no command to allow or refuse it.
The lines on an agent's key limit what it does in AgentBus and with your
integrations. For an agent that still has it, the box limits what its commands
can write.

## Copies from before 0.7.7

Copy is gone. AgentBus makes no copy of a folder, and runs nothing in an old one.

- **Before you upgrade to 0.7.7,** do this on 0.7.6. Let the turns that work in a
  copy end, and let running Applies finish. Then apply or discard what each copy
  holds. After the upgrade AgentBus can do neither.
- **A session that worked in a copy takes no more turns.** Start a new one. What
  was applied or discarded is in its events.
- **An agent saved in Copy mode is refused on a folder,** with 409. It still
  works with no folder. Make a new agent from **Packages** for work on a folder.
- **The old copies stay on disk,** in
  `~/.local/share/agentbus-runner/work/copies` on each machine (or `work/copies`
  in your `AGENTBUS_RUNNER_HOME`). They are plain folders of yours: one may hold
  work you never applied. AgentBus removes none of them, and changes one only when
  you start a session on it. A folder inside one can show in the folder list, as
  any folder you used lately. Once you need nothing in them, you can delete that
  folder yourself.

## Agents from packages

A new agent is always made from a package: a ready-made agent with a name and a role.
`claude`, `codex`, `agy` and `opencode` are general ones, with no role. A tool's name alone runs
nothing: make an agent from its package first. A command is no agent: it is a
turn with no model (`command` on `POST /api/v0/turns`), there on every install.
`GET /api/v0/packages?kind=agent` lists them, and
`POST /api/v0/agents {"from": {"package": "reviewer"}, "with": {"harness": "codex"}}` makes one.
Fields you send win over the package's, such as `name`, `description`, `model` and `access`. The
one you cannot change is `harness`: another tool is another package, or an input of the package
where it has one, as above. The package grants nothing: only who may make an agent
may make one from a package. A package can list the policy lines its role needs, under
`needs.policy`. The list shows them before you make the agent, and the agent's key gets them. Your
own key must hold each `allow` line. Send `policy` to use your own lines in place of the package's. A newer
package changes no key of an agent you already have.

**An agent of your own is a package too.** Send its text in `file`, in place of `from`:

```json
{"file": "package: porter\nkind: agent\nversion: 1\ntitle: Porter\ndescription: Ports code to Go.\nneeds:\n  runner:\n    - {name: claude, how: Install Claude Code.}\nspec:\n  name: Porter\n  description: Ports code to Go.\n  harness: claude\n  access: subscription\n  mode: direct\n"}
```

It is YAML or JSON, at most 64 KiB, and `POST /api/v0/packages/check` checks one without making
anything. The file is used as a listed package is, and gives nothing more. AgentBus does not keep it
as a package. The agent's `from` says `"source": "file"`, so one from a file named `claude` is not
taken for one from the Claude package. List the tool itself under `needs.runner`, as here: a turn is
then refused or waits when no machine has it.

A package can also say what a machine must have, under `needs.runner`:

```yaml
needs:
  runner:
    - {os: linux, short: Use a Linux machine, how: This agent runs on Linux only.}
    - name: claude
      version: ">=2.1.300 <3"
      short: Install Claude Code
      how: curl -fsSL https://claude.ai/install.sh | bash
      platforms:
        darwin: {how: brew upgrade --cask claude-code}
```

An entry is a tool by its `name`, or an operating system (`os`: `linux`,
`darwin` for macOS, or `windows`). A `version` is one or more of `>=`, `>`,
`<=`, `<` and `=` with a version, joined by spaces; all of them must hold.
`how` says how a person gets it, `short` says it in a few words, and `url` is
the page for it. `platforms` gives other words for one system.

An agent keeps the needs its package had when you made it, in `from.needs`. Its
turns run only on a machine that has all of them. The agent's own harness is
always one of them, and a harness it does not run on is not counted. A machine
has a tool when its runner found it, or when a label on the machine names it,
such as `browseros@1.2` (`PUT /api/v0/runners/{id}/labels/{label}`). The
version found or the version of a label will do, whichever is in the range. So
a tool that updates itself is not held to an old label, and a wrong label fails
only when the turn uses the tool. AgentBus installs nothing.

When you ask for a turn that no machine can run, it is refused at once, and the
answer says what is missing and how to get it. When a machine has it but is
offline, the turn waits, and its `wait_why` says so. It also waits when the
machine loses the tool after you asked. Needs never end a turn.

The package list shows whether each need is met now, and `runner_why` says what
no one machine has. You can make the agent before anything is there: it shows
`ready: false`, and `why` says how to get it. An agent whose package lists no
needs has none. Agents made before 0.7.8, with a package or without, have none
either and work as before: their turns run where they did, and `needs_note` says
when the package has come to need more. Make such an agent again from the
package to have its needs. A turn of an agent with no needs,
on a machine without the agent's program, ends failed and says how to install it.

An agent's description is its role, up to 16 KiB. A Claude Code or
Codex turn is told the whole role. OpenCode and Antigravity turns get no instructions (see Known
limits below), so they do not get the role either.

## The box

**The box goes in 0.7.9.** It is a wall AgentBus builds around a turn. From then
on every agent runs without it. What limits an agent is the machine it runs on,
and what its key may do on control. Work you do not trust belongs on a machine
that holds none of your keys.

**In 0.7.8, a new agent has none:** its `box` is `none`. An agent saved before
keeps what it has, and an edit that says nothing of `box` changes nothing. To
take the box off one, send `"box": "none"` in `PUT /api/v0/agents/{id}`. A new
agent has the box in three cases, and `warnings` in the reply says why:

- you send `"box": ""`;
- its key does not allow running without it;
- a turn that runs in the box makes it.

| | In the box | With `box: none` |
|---|---|---|
| Wall around the agent | srt | none |
| Writes | where it works (your folder, or its scratch), its own temp folder, its agent's cache, each agent's own state | anywhere you can |
| Temp folder (`$TMPDIR`) | its own, gone when the turn ends | the same |
| Network | open | open |
| Docker, ssh-agent | open | open |
| Home | yours, with your setup | yours |
| Secrets | readable | readable |
| On AgentBus | what its key allows | what its key allows |

- **Its key decides.** The key must allow `{"action": "box", "on": "Box::none"}`. Your root key
  does, and so does every key nobody narrowed. `forbid box`, `forbid permissions`, or an `allow` list
  without it takes it away. AgentBus reads the key as each turn starts. A running turn keeps what it
  started with.
- **A no ends the turn.** It ends failed, and its error names the line. It never runs in
  the box instead.
- **One scratch always has the box.** `box: none` holds in your folder and in a
  session with no folder. In a scratch asked for with `scratch` `own` whose
  first agent ran in the box, such an agent is refused.
- **Out of the box.** An agent in the box whose key may make or change agents can
  still leave it: it makes one with `"box": "none"` and asks it.
- **What an agent hands on.** A command (`run_command`) runs in its caller's box
  and with its caller's key: in the box when the turn that asked is in it, and
  never able to do what that turn could not. An agent runs as it is saved,
  whoever asks it: a turn in the box that starts an agent of `box: none` starts
  it with no box. To stop that, forbid `startTurn` on that agent on the key of
  the one that asks. One saved with `"box": "asker"` runs in the box of whoever
  asks it, as a command does. Your own "!" line runs with no wall, like your
  terminal, except in such a scratch, or when the key that sends it does not
  allow `Box::none`.
- **Each agent has one build cache on each machine.** Every turn of it in the box
  uses it, in your folder or in scratch, and so does a command it
  hands over. A build one session made is warm in the next. No other agent reads
  or writes it. The runner makes it, and clears it after 24 hours with no turn of
  the agent, when the disk is tight, and when you remove the agent. It never
  clears it while a turn of the agent runs.
- **Not over AgentBus's own folders.** A turn in a folder that holds AgentBus's data, such as your
  home, does not start in the box: the wall cannot keep it from writing there.
- **The runner must be up to date.** Control gives no work to a runner older than 0.7.7.

**The wall.** In the box the whole agent runs inside one wall that AgentBus
builds with srt: its commands, hooks, MCP servers and file tools, the same for
every agent. The agent writes only where it works (your folder, or the session's
scratch), its own temp folder (`$TMPDIR`; the
shared `/tmp` is not writable), its agent's package and build cache, and each
agent tool's own state. Everything else is refused. On a Mac refused writes are in
the record, up to 20 a turn. On Linux the record names a tool call whose output
shows the refusal.
The wall hides AgentBus's data folder (its keys and record). Your setup comes in
read only. A turn on a tool's own login can read that tool's login, as the tool
does in your terminal.

**Every turn has a temp folder of its own,** in the box or not, and so has a
command it hands over. `$TMPDIR` and the like name it. Two turns at once never
share one. It goes when the turn ends, with all in it: a file that a later turn,
or a command it hands over, needs belongs in the folder the agent works in. The
folders are in `/tmp`. Where that is small or kept in memory, set `TMPDIR` for
the runner: they are then in that folder. A tool that does not read `$TMPDIR`
writes the system's temp folder, as before; in the box that is refused. With no
box, a turn whose temp folder cannot be made runs with the runner's own, and the
runner's log says so (`run.temp_none`).

**In the box each tool's own checks are off.** AgentBus turns off Claude Code's,
Codex's, OpenCode's and Antigravity's own permission checks, and Claude Code's
and Codex's own sandbox: the wall is the limit.

**With no box, a new agent's are off too.** It can edit any file your user
account can, with its edit tools and its commands. Four kinds of turn keep their
tool's own limits:

- of an agent saved before 0.7.8, until 0.7.9;
- of a new agent made with `home: person`;
- in a folder that holds AgentBus's own data folder;
- of Claude Code, on a machine whose runner runs as root: it refuses to start
  there without them.

With those limits, Codex runs in its own sandbox. It can write your folder and
temp folders only, or nothing in a folder that holds AgentBus's data, and it
cannot use `run_command`. The other tools' own edit tools stay in the folder, but
not the commands they run. No tool asks before a command.

On every turn each tool's own subagents are off where the tool allows it (the
table under What each agent gets); an agent asks another with `ask_agent`.

**What the box needs.** A runner needs srt for every turn in the box, and for no
other. The release tarball and Homebrew ship AgentBus's own tools, pinned, in
`libexec/agentbus-tools` beside `agentbus`: srt, the Node.js it runs on, and on
Linux bwrap, socat and ripgrep. You install none of them. On Linux they need
glibc, so on musl (Alpine) turns in the box do not run. No git is among them: an
agent uses the machine's git, and on a machine without one it has none. A source
build or `go install` needs srt on PATH, on Node.js 22.12 or later (on Linux
also bwrap, socat and ripgrep), until it fetches the tools itself.

## Archive a session

`PATCH /api/v0/sessions/{id}` with `{"archived": true}` archives a session. Only
an API key may do it, never a turn.

- **The sessions it opened by asking go with it,** at any depth, and so do the
  commands it handed over. Turns already sent run first. A session opened with
  `report: none`, or by a step of an automation, stays: no result of it comes
  back, so it is below none. Archive it by itself.
- **Their files are removed:** session homes and scratch. Work in a scratch that
  was not pushed goes too, and nothing checks for it. A scratch that another open
  session uses stays.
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
| The box: AgentBus's wall around the whole turn | yes, checked live | yes, checked live | yes, checked live | yes, checked live on its own login | a command runs in its caller's box; your own "!" line has none, as The box says |
| Every model call recorded | yes | yes | yes | yes | no model calls |
| AgentBus builds each turn's history (own replay) | yes | yes | yes | no: the vendor's own resume | not needed |
| A note reaches a running turn | yes | yes | yes | at the next turn's start | no |
| Can ask other agents, run_command | yes | yes | yes | yes | no |
| Can be the reviewer (asked with ask_agent) | yes | yes | yes | yes | no: it has no model to read a turn |
| Turned off by AgentBus | its own subagents and agent messaging: it asks with `ask_agent` | its own subagents, ChatGPT apps and plugins | its own subagents | nothing: it cannot turn off its own subagents | none |
| Known limits | its Chrome browser does not run, since it needs the tool's own sign-in | does not run in the box in a folder that holds AgentBus's own data folder | gets no instructions, only AgentBus's tools; with its own limits on, it runs without edits below a git repository's root, since OpenCode would edit the whole repository | gets no instructions, only AgentBus's tools; it cannot turn off its own subagents | runs one command line; an agent starts one with run_command, you with a "!" line |

## Logins and keys

A turn on a subscription uses the tool's own login on the machine that runs it: run
`claude auth login` or `codex login` there once, or run `agy` and log in. The tool's calls still
go through AgentBus, so every call is recorded. The Machines page shows each tool's login on each
machine: Logged in, Not logged in, or Unknown. A turn on a machine where the tool is not logged in
ends with a sentence that says how to log in. So does a turn whose login stops working while it
runs: it names the tool, the machine and the command to log in with, then what the tool said. The rest of your setup comes along, since the turn
runs in your real home: `CLAUDE.md`, hooks, plugins, skills, and logins such as `gh`, `aws`,
`ssh` and `gitconfig`.

From 0.7.8 a new agent gets a home of its own unless it is made with `home: person`. Its
home holds nothing of yours: only what the agent writes there and its memory files, the `.md` files
of its package's or its own `memory`. Each file is given once to its home on each machine, and
again only in a home made anew or for another tool when you change its harness. From then on it is the agent's: AgentBus never overwrites it, writes it again or removes it. What the agent must
always be told goes in its `description`, which every turn gets. A Claude Code agent loads no MCP
server from the folder's `.mcp.json`, only AgentBus's tools. Codex and Antigravity still load what
the folder's own files name. To give an agent a server, add an integration. The folder's own `CLAUDE.md`, `AGENTS.md` and `.claude` files
still load. The agent's `login` says which login its turns use. A Claude Code agent on a
subscription has `login: machine`: its turns use the login already on the machine that runs them,
the one `claude auth login` made there, with its settings and sessions in its own home. There is
no line to run for it. An agent on a key has `login: none` and never uses a login of the machine's.

A Codex or Antigravity agent with `home: agent` (`login: home`), and a Claude Code one saved
before 0.7.8 (no `login`), on a subscription, runs on a login of its own on each machine. It
never uses yours. Until its home on a machine is signed in, its turns there end with a sentence that
names the machine and says where to copy its login line: the agent's page in the cockpit, under Logins. The first turn there makes the home and ends so. `GET /api/v0/runners`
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
it sees an SSH session. The tool keeps the login there and renews it itself, but for one case: on a Mac, Claude Code
cannot save a renewed login from inside the box. After about 8 hours its turns fail, and you sign the
home in again by hand, with the line on the agent's page (until 0.7.9, when the box goes). AgentBus never reads, copies or renews it. The
agent's turns on that machine then use it, and no key or token set in the runner's environment or
in a settings file. A machine reports a new sign-in within about a minute: a turn sent before that
may still end so, so send it again. The agent's home never holds anything of your login,
so signing it in never touches yours. A link to a login in its home is removed.

If the tool later reads that login signed out, or it stops working while a turn runs, the turn
ends and says where to copy the login line, then what the tool said. A login stays on the machine where it was signed in. A turn that names no machine can go
to a machine where the home is not signed in, and then ends naming that machine: sign the home
in there too, or name the machine. `home` cannot be changed later: to use your own login, create
another agent with `home: person` and start a new session with it.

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
key, the last one too, with `DELETE /api/v0/keys/{id}`. If a key's secret leaks, replace it with
`POST /api/v0/keys/{id}/secret`: the key and all it made go on. Anyone with a key controls your agents, so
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

An integration may have its server on the runner's machine. The same lines decide it.
Only a turn can use it, since an API key alone runs on no machine.

A key with no such line uses every integration you add. No call waits for you.

You cannot hand down more than a key holds. A line that names something that does not exist yet is
kept, with a warning, and matches nothing until it does. Change a key's policy with
`PATCH /api/v0/keys/{id}` and the `version` you read. The key's next request follows it, and an
agent follows it from its next turn: a running turn keeps what it started with.

**To limit what an agent does,** write lines on its key. This one starts no other agent but
Reviewer:

```json
{"forbid": [{"action": "startTurn", "on": "Agent::**", "except": ["Agent::Reviewer"]}]}
```

A refused call answers 403 and says which key and which line refused it. The record keeps it too.

**Every agent has a key of its own**, made with it. Its turns act with that key, whoever asked, and
what they make is below it. It has no value. To make an agent that may do less, send `policy` with
`POST /api/v0/agents`; to change it later, `PATCH` the key its `key_id` names. An
agent whose key holds `forbid permissions` makes no keys.

Revoking a key ends it and every key and agent made below it, from their next use.
What a key makes belongs to it. So a turn belongs to its agent's key and to every key of whoever
asked for it, all the way up: when A asks B and B asks C, C's turn belongs to the keys of all three.
Once one of them has ended, a turn that runs is not stopped: it may finish and hand in its work, but it sends nothing more through AgentBus, and starts,
makes, changes and ends nothing. One that waits does not start. `GET /api/v0/keys/{id}/made` lists what ends first, and
apart from it the turns that run on, for you to stop. An agent whose key ended, or that you removed,
takes no new turn: the refusal names the key to a caller that may read it.

An assistant outside uses the same key with the tool server, `POST /api/v0/mcp`
(MCP over HTTP), and the header `Authorization: Bearer <key>`. It lists
`read_api`, which makes one GET and is marked read-only, `call_api`, which makes
any call, and the tools of the integrations the key may use, except those that
run on a runner. `ask_agent`, `run_command`, `run_automation` and the like are for turns only.

## Following up with an agent

`ask_agent` opens a new session on the agent asked. To follow up, an agent names
that session (`session`). The message goes to the same agent, in the same place,
with its earlier work. If that agent is idle, the message is its next turn. If
it is working, the message may reach the running turn as a note.

An agent may continue the sessions that belong to its key: those it opened, in
any of its sessions, and those opened by the work it asked for. It may continue
no other: not one another agent opened for you, and not one from before 0.7.6.

## Session history

AgentBus keeps each conversation's history within a budget of the model's window; the record keeps
every byte.

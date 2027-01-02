# Where agents work, in detail

The README gives the short version. This page has the details: where an agent
works, what it can reach, what each agent gets, logins and keys. How to start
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
- **Git works there** as in any folder: clone, config, hooks, commit.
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

An agent works in the folder itself, and its edits land there at once. An
agent runs as you there: see [What limits an agent](#what-limits-an-agent).

An agent's `mode` is `direct`, the one there is. Its package gives it, or you
send it with `POST /api/v0/agents`. It is set when the agent is made and never
changed.

What the agent may do in AgentBus is up to the lines on its key. Each agent has
one, made with it, and it takes nothing away unless you or its package say so. So
an agent from a general package (`claude`, `codex`, `agy`, `opencode`) manages
AgentBus as you can, automations included. It can:

- replace or remove any saved secret, and list their names, never a value;
- add or remove any integration, with its token;
- add or remove any tool, for every agent on control.

Your machines, agents, automations and keys it cannot change: what it makes is
its own, below its key. It never does more than the key that made it. One thing
it never does: a turn cannot archive a session, whatever its key allows.

To let it do less, narrow its key: send `policy` with `POST /api/v0/agents`, or
change it later with `PATCH /api/v0/keys/{id}`. `GET /api/v0/keys` lists each
agent's key by `agent`. `{"forbid": [{"action": "permissions"}]}` takes managing
away, all of the above. The role packages bring that line or an allow list. The
change holds from its next turn.

A command has no mode. To run one in a folder, make a workspace of mode `direct`
on it and run the command in a session there. Or send no folder: it runs in a
scratch.

No tool call waits for you, and AgentBus reads no command to allow or refuse it.
The lines on an agent's key limit what it does in AgentBus and with your
integrations.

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

A new session on a machine that lacks something is refused in the same words.
The agent's `cannot_run_on` (`GET /api/v0/agents/{id}`) lists each such machine
and why, so you can pick another first. The cockpit's New session offers only
machines the agent can run on.

The package list shows whether each need is met now, and `runner_why` says what
no one machine has. You can make the agent before anything is there: it shows
`ready: false`, and `why` says how to get it. An agent whose package lists no
needs has none. Agents made before 0.7.8, with a package or without, have none
either and work as before: their turns run where they did, and `needs_note` says
when the package has come to need more. Make such an agent again from the
package to have its needs. A turn of an agent with no needs,
on a machine without the agent's program, ends failed and says how to install it.

An agent can also say what a machine must have itself, in its own `needs`: the
same list, with the same check, as a package's `needs.runner`. Set it when you
make the agent, or with an edit (`PUT /api/v0/agents/{id}`). An edit that leaves
`needs` out keeps them, and `[]` removes them. This works for any agent, made
from someone else's package too. Its turns then run only on a machine that has
all of `from.needs` and all of `needs`, by the same rule. To keep a daily
automation's agent on the machine that is always on, label that machine and
need the label:

```sh
# AGENTBUS is control's address, KEY an API key of yours
curl -X PUT -H "Authorization: Bearer $KEY" \
  "$AGENTBUS/api/v0/runners/<machine id>/labels/always-on"
curl -X PUT -H "Authorization: Bearer $KEY" \
  "$AGENTBUS/api/v0/agents/<agent id>" -d '{"name": "Nightly",
  "harness": "claude", "access": "subscription", "model": "sonnet",
  "needs": [{"name": "always-on", "how": "Runs on the office server only."}]}'
```

Send the agent's `name`, `harness`, `access` and `model` as they are now: an edit
clears a model that is left out.

A laptop that joins now and then never takes its turns, even when it is free,
and a step of an automation that asks the agent waits for that machine. The
name of a need is a label's name, so `always-on` works, and `how` is required,
as in a package: `why` on the agent shows it.

An edit that adds a need a session's machine lacks holds that session: its
queued turns wait, and say why in `wait_why`, a new turn there is refused, and
neither goes to another machine. A turn already running ends where it is. Remove
the need, or give the machine the label, and the waiting turns run. What an agent
with `needs` of its own needs is told only to a key that may read the agent.

An agent's description is its role, up to 16 KiB, and a turn is told all of it. Before the role it is
told the [rules](#rules-for-the-keys-below) of the keys above the agent's. A Claude Code or Codex turn
gets both by the tool's own flag. OpenCode and Antigravity have no such flag, so their turns get both at
the head of the message, before your words. So does a Codex turn when your `config.toml` sets
`developer_instructions`, or when the text is too long for the flag. In the record your prompt stays as
you wrote it.

What a turn is told in its message opens by saying that only these rules and this role hold now, in place
of any told earlier. It says so too when the last rule was taken away.

What instructs an agent belongs to its turn: the rules, its role, its `CLAUDE.md` or `AGENTS.md`, its
memory index and its skills. Each turn starts a new process, which reads them as they are then, and
AgentBus puts the earlier turns in front of its requests. It keeps one copy of each there, and only while
it is what this turn is given. A copy that changed or was removed is taken out, and the new one goes with
your message. That holds for what is told at the head of a message too: while it stays the same, later
messages go out without it. AgentBus finds these places by its record of each turn, not by how a text
reads, so what you quote in a message is not taken for one of them.

While nothing changes, what was sent before stays as it was and the vendor's prompt cache holds, until the
history is shortened to fit its budget. A change costs the cache once: the first one what follows the old
copy, mostly the whole conversation, a later one what follows the last change. What stands at the head of the request costs the whole each time: in Claude
Code a rule or the role, in OpenCode its `AGENTS.md` and skills. When text in Claude's earlier messages
changes, its thinking after that place is left out. A changed rule or role alone leaves the thinking in.

Some things stay in the earlier turns as they were said: where a turn ran, what it was allowed, the date,
a file read for an `@path` in a prompt, and a `CLAUDE.md` of a subfolder that the tool read while it
worked. Claude Code's list of skills only grows: a new or changed skill is told, and the older text stays,
as in the tool itself.

With `-replay=false` Claude Code and Codex resume a conversation themselves. Each turn is then told
everything again in the same way, because the tool can lose it, for example when it compacts the
conversation. While the tool still holds what the conversation began with, it ignores the flag. So it
resumes only while nothing of that changed: the rules, the role, the names of the agent's files,
where it works, and the folder's `AGENTS.md` where AgentBus gives it (Claude Code, in a folder that has a
`CLAUDE.md` too). After a change, the next turn starts a new conversation with the earlier turns as text:
your messages and the final replies, without the tool calls. That text also holds what came before a
`/clear`.

A conversation begun in a terminal always goes on by the tool's resume, and is told its rules and role in
each message.

Antigravity runs a message that starts with `/` as its own command, and text before it would stop that.
So with no rules, such a turn goes without its role. So does one whose prompt leaves no room for the
role. The turn's `turn.started` says so in `unkept`, and that the model was not told that earlier rules
have ended. Under rules the turn is always told them, and the line is then plain text to the tool. When
Claude Code resumes a conversation for such a line, it is not told who asked, and `unkept` says so. Where
it is told in its messages, as in a session begun in a terminal, the rule for Antigravity holds for it too.

## What limits an agent

**The machine it runs on, and what its key may do on control.** AgentBus puts no
wall round an agent. It runs as your user account: it can read and write what you
can, with the network, Docker and ssh-agent open. Work you do not trust belongs
on a machine that holds none of your keys.

**The box is not used since 0.8.** It was a wall AgentBus built round a turn.

- **An agent saved with it** keeps its id, key, sessions and home, and runs
  without it.
- **A scratch that ran everything in the box** goes on with its files, for any
  agent.
- **An agent has no `box` any more.** A request that sends it is refused, as one
  with any unknown field is, and no reply has it.
- **A key's lines on `box`** are kept and match nothing, so no key stops an agent
  for running without it. A line with `except: ["box"]` skips nothing, and the
  rest of it holds. A new line that names `box` is saved with a warning, as one
  with any word AgentBus does not know. You can take such lines off, and still
  make and change the keys below.
- **A machine needs nothing for it:** no srt, no Node.js and, on Linux, no bwrap,
  socat, ripgrep or AppArmor profile. A release from 0.8 carries none of them.
- **The build cache each agent had in the box** is not used. A turn uses your
  account's own caches. The runner clears an old one after 24 hours, or sooner
  when the disk is tight. 0.8 is the one release that clears them.
- **Old turns in the record** still say which wall they had, in `wall` on
  `turn.started`. Each new turn says `direct`.

**A command an agent hands over** (`run_command`) runs as the agent's turn does,
with its key. Your own "!" line runs like your terminal.

**Every turn has a temp folder of its own,** and so has a command it hands over.
`$TMPDIR` and the like name it. Two turns at once never share one. It goes when
the turn ends, with all in it: a file that a later turn, or a command it hands
over, needs belongs in the folder the agent works in. The folders are in `/tmp`.
Where that is small or kept in memory, set `TMPDIR` for the runner: they are then
in that folder. A tool that does not read `$TMPDIR` writes the system's temp
folder. A turn whose temp folder cannot be made runs with the runner's own, and
the runner's log says so (`run.temp_none`).

**Each tool's own checks are off.** AgentBus turns off Claude Code's, Codex's,
OpenCode's and Antigravity's own permission checks, and Codex's own sandbox. An
agent can edit any file your user account can, with its edit tools and its
commands. Two kinds of turn keep their tool's own limits:

- in a folder that holds AgentBus's own data folder, such as your home;
- of Claude Code, on a machine whose runner runs as root: it refuses to start
  there without them.

In a folder that holds AgentBus's data, Codex runs read-only and cannot use
`run_command`. The other tools' own edit tools stay in the folder and off
AgentBus's files, but not the commands they run. No tool asks before a command.

On every turn each tool's own subagents are off where the tool allows it (the
table under What each agent gets); an agent asks another with `ask_agent`.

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
| Every model call recorded | yes | yes | yes | yes | no model calls |
| AgentBus builds each turn's history (own replay) | yes | yes | yes | no: the vendor's own resume | not needed |
| A note reaches a running turn | yes | yes | yes | at the next turn's start | no |
| Can ask other agents, run_command | yes | yes | yes | yes | no |
| Can be the reviewer (asked with ask_agent) | yes | yes | yes | yes | no: it has no model to read a turn |
| Turned off by AgentBus | its own subagents and agent messaging: it asks with `ask_agent` | its own subagents, ChatGPT apps and plugins | its own subagents | nothing: it cannot turn off its own subagents | none |
| Known limits | its Chrome browser does not run, since it needs the tool's own sign-in | runs read-only in a folder that holds AgentBus's own data folder, and cannot use run_command there | gets its rules and role in its message, not as instructions; with its own limits on, it runs without edits below a git repository's root, since OpenCode would edit the whole repository | gets its rules and role in its message, not as instructions; it cannot turn off its own subagents | runs one command line; an agent starts one with run_command, you with a "!" line |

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
home holds nothing of yours: only what the agent writes there and the agent's files. AgentBus holds
those files, and the home on each machine has a read-only copy. Each turn starts with the files as
AgentBus has them then, so the agent is told the same on every machine.

An agent's files are its tool's instruction file (`CLAUDE.md` for Claude Code, `AGENTS.md` for Codex
and OpenCode, `GEMINI.md` for Antigravity), other `.md` files, and its skills: any file in
`skills/<name>/`, or `config/skills/<name>/` for Antigravity. A path has at most 200 bytes, and no
file or folder in it may start with a dot, in a skill too. Outside a skill, no folder may have a dot
in its name, unless it ends in `.md`. A skill's file need not be text. It is
not marked as a program, so a skill runs a script as `sh script.sh`. No other file can be given, so a
login or a setting there is never touched. A package gives an agent its first files. Write one with
`PUT /api/v0/agents/{id}/files/{path}`, with the file's bytes as the body, and remove one with
`DELETE`. Read the agent first and send its version, its `ETag`, in `If-Match`: if the agent has
changed since, the write gets 412 and changes nothing.

```sh
curl -fsS -H "Authorization: Bearer $KEY" --etag-save agent.etag "$AGENTBUS/api/v0/agents/{id}"
curl -X PUT -H "Authorization: Bearer $KEY" -H "If-Match: $(cat agent.etag)" \
  --data-binary @SKILL.md "$AGENTBUS/api/v0/agents/{id}/files/skills/review/SKILL.md"
```

A file has at most 1 MiB, and an agent at most 2,000 files and 16 MiB. A write over a limit is refused.
The bytes of a file you replace or remove stay in `files` in control's data folder in this release.
Back that folder up with the rest: an agent whose file is missing there starts no turn that needs it.

A change made in the home lasts until the agent's next turn there. That turn moves the
changed file to `memory-kept` in the home, and its `run.started` names it in `home_kept`. The home
keeps the newest 100, and they go with the home. A file you remove leaves each home the same way. Other
files the agent writes there are its own, and stay on that machine. A Claude Code agent loads no MCP
server from the folder's `.mcp.json`, only AgentBus's tools. Codex and Antigravity still load what
the folder's own files name. To give an agent a server, add an integration. The folder's own `CLAUDE.md`, `AGENTS.md` and `.claude` files
still load. The agent's `login` says which login its turns use. A Claude Code agent on a
subscription has `login: machine`: its turns use the login already on the machine that runs them,
the one `claude auth login` made there, with its settings and sessions in its own home. There is
no line to run for it. An agent on a key has `login: none` and never uses a login of the machine's.

A Codex or Antigravity agent with `home: agent` (`login: home`), and a Claude Code one saved
before 0.7.8 (no `login`), on a subscription, runs on a login of its own on each machine. It
never uses yours. Until its home on a machine is signed in, its turns there end with a sentence that
names the machine and says where to copy its login line: the agent's page in the cockpit, under Logins.
A new agent's line is there within a few seconds, before any turn, on each machine that is online, has
the tool and runs AgentBus 0.8.0 or later: the runner makes the home as soon as the agent is saved.
It does this for up to 256 agent homes a machine; past that, and for an agent saved before 0.7.8,
the first turn there makes the home and ends saying so. `GET /api/v0/runners`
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
in a settings file. The first turn after the sign-in runs, though the machine reports the new login
only within about a minute. When you sign in again after a login stopped working, a turn sent before
that report may still end so: send it again. The agent's home never holds anything of your login,
so signing it in never touches yours. A link to a login in its home is removed.

If the tool later reads that login signed out, or it stops working while a turn runs, the turn
ends and says where to copy the login line, then what the tool said. A login stays on the machine where it was signed in. A turn that names no machine can go
to a machine where the home is not signed in, and then ends naming that machine: sign the home
in there too, or name the machine.

An edit changes `home` either way (`PUT /api/v0/agents/{id}` with `home`). The agent keeps its
id, key, sessions and record, and `login` is set as a create sets it. Its next turns run in the
new home, their conversation taken from the record; a turn already asked, or running, ends in the
home it was asked in. The agent's own home stays on each machine as it was, with its login and
what it wrote there, and is used again when it goes back: to undo, make the same edit back.
Nothing is deleted or converted. An agent moved to `home: person` keeps its files on AgentBus,
unused: no turn writes them in your home. The reply's `warnings` name each machine where a turn
would now lack a login, in the words that turn would end with. A move to `home: person` gives the
agent your own setup of its tool there, so it is decided as a create of such an agent is: a key
that may not make an agent may not move one there.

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
open Machines in the cockpit and press **+ New**. It shows one command, with a code in it. Run it on
the other machine: it adds the machine and runs its runner. See `agentbus join --help`.

## The sign-in link

`agentbus up` prints a sign-in link, `http://127.0.0.1:8787/?t=…`, and `-open` also opens it. With
`-url https://control.example`, behind a proxy, the link starts with that address instead. The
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

**A key sees what it and the keys below it made, and nothing else.** Give two
people a key each and neither sees the other's key, agents, sessions or
automations. Your root key sees all of them. To share, name the thing on the key that made it:

```json
{"allow": [
  {"action": "read"}, {"action": "write"}, {"action": "delete"},
  {"action": "send"}, {"action": "permissions"},
  {"action": "read", "on": "Agent::Codex"},
  {"action": "startTurn", "on": "Agent::Codex"}]}
```

- Every key below this one now sees Codex and may ask it, and may not change it.
- The first five lines keep what the key could do. A list is all a key may do, so
  a key that had none loses the rest without them. The reply warns you.
- An agent has a key too, below the one that made it. Your agents need no such
  line to see each other: an agent also sees the agents, sessions, automations and
  keys that the key that made it made itself. Its own lines decide what it does with
  them. It does not see what another agent made by itself, nor what a key above
  its maker made.
- `read` on `Session::*` shares every session the key opened, to read. Nobody
  sends to one, runs a command in it or opens another beside it with that alone.
  Share `startTurn` too to let the keys below send, and `runShell` to let them
  run commands there.
- A key is shared as an agent is, with `getKey` on `Key::ci`. That shows its name
  and its lines. Reading a key is at `permissions`, so `read` does not share it.
- A timer that names no session cannot be shared: only its key, the agents that
  key made, and the keys above it see it.
- `forbid startTurn` on a session holds where another key shares it. In a key's
  own sessions it does nothing: name the agent there.
- On a key that did not make the thing, such a line only narrows.

### Rules for the keys below

A key can hold `rules`: a text for every agent below it, at any depth. Each of their turns is told
the rules of every key above the agent's own, from the top down, and then the agent's role.

```sh
# the key's version, from GET /api/v0/keys/{id}
curl -X PATCH -H "Authorization: Bearer $KEY" "$AGENTBUS/api/v0/keys/{id}" \
  -d '{"version": 1, "rules": "Write plainly. Never push without my word."}'
```

- **Rules on your root key reach every key there is,** also one you gave to another person. To keep
  rules to your own agents, make a key for them below the root and put the rules there.
- They never apply to the key that holds them. That key changes them, or one above it. So no agent
  changes the rules it is under. It can read them: `rules_above` in `GET /api/v0/keys/me`.
- A change names the `version` it read. If the key changed since, it is refused with 409.
- A change reaches each agent at its next turn. A Claude Code or Codex turn of an open session then
  reads the conversation once without the vendor's prompt cache, from the changed text on.
  Where the tool itself would resume the conversation (`-replay=false`), that turn gets the earlier turns
  as text instead, once.
- A key holds at most 16 KiB. One turn is told at most 64 KiB, its role included. Over that the turn
  ends failed and says so. Nothing is cut.
- Antigravity turns hold the rules in each message, so a long session with long rules carries them once
  for every turn it still remembers. So does OpenCode with `-replay=false`. Keep rules short there.
- Antigravity takes its message as one argument, and Linux allows 128 KiB for one. When the rules, the
  role, the earlier turns and the prompt are longer, the turn ends failed and says it is the size.
- **Put nothing secret in rules.** Whoever may read a session reads the rules its turns were told, also
  one who may not read the key they came from.
- A turn that reads your own home reads your own files there too, so a rule that stands in both is told
  twice.

The turn's `context.added` in the record holds the text it was told, with the id of the key each rule
came from.

**To let one key see all that another's tree holds,** put a line on the key that
should see. `key_0123456789abcdef` is the id of Team A's key here. This auditor
reads what Team A and every key below it made, and may
change none of it:

```json
{"name": "auditor", "policy": {"allow": [{"action": "read", "on": "Tree::key_0123456789abcdef"}]}}
```

- `Tree::` takes one key's id, as `GET /api/v0/keys` lists it, and no name or `*`.
  Anything else is refused as the line is saved.
- It works with every level and action, in `forbid` and in `except` too.
- The row of each key in the tree lists the auditor by its id (`seen_by`): each key
  that holds an allow line on a tree the key is in, when that line gives it the
  tree for at least one action it names. Forbid lines and things named in `except`
  are not looked at, so a key whose other lines narrow or stop it is listed too.
- Add `{"action": "stopTurn", "on": "Tree::key_0123456789abcdef"}` and it may stop a turn there,
  and nothing more.
- Only who sees that tree can give it. The keys below the auditor do not get it.
- A list is all a key may do, here too. Add the other lines it needs. An agent
  needs `{"action": "mcp"}`, with no `on`, for its tools.
- Reading a key is at `permissions`, so `read` shows no keys. Add `listKeys` and
  `getKey` on the tree for that. The list of automations holds those the key may
  run, so it needs `runAutomation` there.
- Whoever may ask an agent with such a line reads through it. Do not share it with
  keys that see less.

**An integration is used by a line too.** The action is `use` on `Integration::github`. Each call is
also at a level: a clone or a fetch is `read`, a push or a new pull request is `write`, and a
new issue or a comment, which posts as you, is `send`. This keeps an agent to reading GitHub:

```json
{"forbid": [
  {"action": "write", "on": "Integration::github"},
  {"action": "send", "on": "Integration::github"}
]}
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

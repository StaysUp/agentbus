# Changelog

One line per change. Each release's page holds the detail.

Changes not yet released are files in [changes/](changes/). They join this file
at release.

Versions 0.2.0, 0.5.3, 0.6.8, 0.6.9 and 0.6.13 were never released. 0.2.0 was
tagged but shipped as 0.3.0.

## 0.6.16 (2026-12-13)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.16)

### Security

- **Keys have a policy, and Direct agents act as you.** Every API key
  stores a policy and who made it; every key is Direct in this release, and
  keys made before stay Direct. A Direct agent can now manage AgentBus as you
  can: settings, saved agents, keys and approvals. Copy and Sandbox agents act
  only on their own work and make no keys. Revoking a key revokes the keys
  made below it and stops their running turns.

### Breaking

- **A new agent needs a mode.** `POST /api/v0/agents` without `mode`, or
  with a word other than `direct`, `copy` or `sandbox`, is refused with 400:
  `mode must be direct, copy or sandbox`. Before, it made a Copy agent. An
  edit that leaves `mode` out still keeps the agent's mode.

### Added

- **ask_agent can follow up in the same session.** Name the session an
  earlier ask gave you: the agent gets the message in the same copy, as its
  next turn, or steered into its running turn. Only sessions your session
  opened, or ones below them, can be continued.
- **Browse and make folders on a machine through the API.** POST
  /api/v0/folder-lists lists the folders in one folder, starting at the home
  of the machine's runner. POST /api/v0/folder-makes makes a new folder.
  GET /api/v0/folder-checks/{id} reads the result of each. A new folder is
  not a session: start one in it with a typed folder, as before.
- **Every turn names its key and its policy**, including turns an agent asked
  for, delivered results and retries. A runner cannot set them.
- **Settings changes and approval answers name who made them** (`by`).
- **Every call is priced at API prices**, subscription calls included. A call
  with no known price reads as unknown in every total, never $0.
- **`turn.started` says where its model came from**: `request`, `agent`,
  `session` or `harness`.
- **Search in a large session is faster**: a background index skips pieces
  that cannot match.
- **start_agent starts an agent in a new copy of your folder** in one tool
  call, in the agent's mode narrowed to yours, and its result comes back to
  you once. It never holds up your own session, as ask_agent's can.
- **See the processes a turn started.** GET /api/v0/turns/{id}/processes
  lists each one still running, with its pid, command line and how long it
  has run. The machine that ran the turn answers.

### Changed

- **On a Mac, Copy and Sandbox turns run the developer tools' own `git`,
  `make` and `python3`** in place of the `/usr/bin` shims, which wrote a
  refused cache file and started slowly when HOME was changed. The folder
  goes just ahead of `/usr/bin` on PATH, so a Homebrew `git` still wins.
- **A turn's end stops the processes it started**, detached ones too, as
  best it can: a process that clears its own environment can slip past.
  Before, a turn that finished by itself left its servers running. A
  restarted runner stops what its ended turns left, and closing a copy
  stops what still runs in it. Run a long-lived process in your turn or
  with `run_command`.
- **The turn list, the plan usage on Subscriptions and control's once-a-second
  check for lost runners read only the rows they need**, so they no longer
  slow down as the record grows. A store gets its kept plan readings on its
  first start after the upgrade.

### Fixed

- **Antigravity finds its login in Copy and Sandbox on a Mac.** agy 1.5.29
  keeps it only in the Keychain. Its session's home now links your Keychains
  folder, so the turn works as in Direct. With no Antigravity login in the
  Keychain, the turn ends at its start and says how to log in, instead of
  waiting a minute on a sign-in link.
- Saving an app with a streaming step now returns a validation error.
- **The record no longer grows with every call by a list the agent resends
  whole.** A large value in a model request's top-level fields is now kept
  once and named by its hash, as the conversation is. A runner sends it the
  same way (runner protocol 14); control still takes runners on 13. Calls kept
  before read as they did.
- **zsh here-documents and macOS `tar` work in Copy and Sandbox.** zsh's
  temp files (`TMPPREFIX`) go in the turn's own temp folder, and `$TMPDIR`
  ends in a slash, as macOS's does.
- **Go no longer makes refused writes for its telemetry in Copy and
  Sandbox.** Its counts go to the session's cache, and your `go telemetry`
  setting still holds there.
- **A refused write in the system's temp folder says what to do:** use
  `$TMPDIR`, and give `mktemp` a template there.
- **The record shows the refused writes that matter.** Writes an agent's
  CLI makes that the wall refuses on purpose are marked `expected` and no
  longer use up a turn's 20. Names that differ only in a random part are
  one event with a `count`.
- **A folder inside a git repo, not at its top** (one package of a monorepo),
  now keeps the repo's .gitignore rules and tracked files in its copy, so
  Apply carries the same files git would (#428).
- **A list of models no longer waits on a process the harness left running:**
  Antigravity's models on an API key held the request, and each one after it,
  until that process ended (#339).
- **Each turn is told its real mode.** A Direct turn was told it worked in
  a copy and could not apply. The context now names the mode its workspace
  runs in, and points to the tools and the guide for the rest. Instructions
  still holding an old default read as the new one; edited ones are kept.
- **The OpenAPI document marks `mode` as required for `POST /api/v0/agents`**
  with its three values (`direct`, `copy`, `sandbox`), and restricts `mode` on
  edits to those values or empty/null to keep the current mode.
- The OpenAPI document no longer marks every policy key as required in the
  body of `PUT` and `PATCH /api/v0/settings/permissions`: a client sends only
  the keys it sets, as the service has always taken them.
- **An OpenCode older than 2 is refused with why.** A turn on OpenCode 1.x ended
  with OpenCode's own usage text. The turn is now refused, and the reply names
  the version found, the one needed and how to install it (#347).
- **A machine control refuses for running an older AgentBus now reads as that,
  whatever protocol its last call named** (#337). One whose call named no
  protocol at all read as "has not reported", or, for up to three probe
  intervals after a report it sent under a newer release, as signed in with its
  tools available.
- **A session in a workspace still being checked is accepted.** POST
  /api/v0/sessions no longer answers "no such workspace" while a typed
  folder is checked: its turns wait, then run, or end failed with the
  check's reason.
- **A Claude session you keep going no longer fails after its history is
  shortened** (#181). The `thinking` blocks from the first message a step
  changed on are left out, so Claude no longer answers 400 ("The block is
  bound to a different conversation"). A reply that held only reasoning becomes
  a note. Codex and OpenCode reasoning is not touched.
- **A queued turn's ahead count includes a job that is still finishing.** The
  previous job holds the workspace until it ends on control, including after
  its agent exits.

## 0.6.15 (2026-12-09)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.15)

### Security

- **API keys replace the main token.** Every key is the same kind: a name and
  your authority, shown once, kept only as a hash. Any key can be revoked,
  the last one too (`/api/v0/keys`). Every call is recorded under the key's
  name. Your old token keeps working as your first key. A new install shows
  its first key once, on the terminal. Keep keys where you like.
- **`agentbus open` needs no key.** It asks `up` through a socket in the data
  folder that only your OS user can open, with a proof read from the data
  folder, which no Copy or Sandbox turn can read. Run it on the machine to sign in
  again, even with every key revoked. Each sign-in is a key named after the
  browser and the day, which you can revoke.
- **Upgrade to 0.6.15 when no turn is running.** Turn tokens are now signed
  with keys of their own, made at the first start, never from a key. A turn
  that runs across the upgrade loses its token and ends.
- **A header credential written after a tab is hidden** in the record, as one
  after a space was (#301, thanks @ishahbazhassan).

### Breaking

- **Each saved agent has a `mode`**: direct, copy or sandbox.
  `POST /api/v0/agents` and `PUT /api/v0/agents/{id}` take it; a new agent
  with none is copy, and an update with none keeps it. `GET /api/v0/agents`
  shows it.
- **A session's turns are held to its agent's mode.** A copy or sandbox
  agent's turn in a workspace that works in the folder as it is, or a sandbox
  agent's in a copy workspace, is refused with 409 and starts nothing. The
  409 names the agent, both modes, and the call that changes the agent's
  mode. A direct agent works in any workspace, in that workspace's mode.
- **Asking a narrower agent gets it its own workspace.** When `ask_agent` or
  `review_turn` asks an agent whose mode gives less room than the asker's
  workspace, its session opens in a new workspace of the agent's mode, marked
  `asked`. From a direct workspace it is a copy of the same folder. From a
  copy (a sandbox agent) it is made from the asker's copy as it is now, so
  the agent sees the unapplied work; its own changes there are never applied.
  Its `.git` is a repo of its own, as in any copy: no remote, hook, stash or
  reflog of the asker's comes with it. This holds for every workspace made
  from another's copy.
  The agent's writes stay in its workspace. Both tools now return the
  workspace. `POST /api/v0/sessions` takes `agent` for this.
- **A reviewer reads only what it reviews.** `review_turn`'s reviewer may read
  the reviewed turn (the turn, its diff, changes and record), or the asker's
  unapplied set, and nothing else of the asker's. A turn the asker may not
  read is refused with 403. `POST /api/v0/sessions` takes `reviews`.
- **An asked workspace is put away by itself.** When a turn in it ends with
  nothing to apply, stopped turns too, its copy is removed at once. With
  changes it stays until they are applied or discarded. A later turn in the
  session makes a fresh copy: from the asker's copy while that still holds
  the work it was made from, else from the folder.
- **On upgrade, each agent takes the mode of its latest session**, once.
  Existing workspaces keep their mode. ⚠️ An agent never used in a session,
  such as a default agent (claude, codex, agy), becomes **copy**, so its
  turns in a direct workspace now get 409. To set it direct, send
  `PUT /api/v0/agents/{id}` with its name, harness and access, and
  `"mode": "direct"`.
- **A Copy or Sandbox turn never applies**, even with Agents may apply on: its
  token gets 403. A Direct turn applies a copy its session made, and any other
  in its reach when Agents may apply is on. The person's own token applies.
- **A turn's mode decides what its token may do**, read from the turn's job:
  where it reaches and whether it applies. Nothing else about the turn does.

### Added

- **A turn knows its agent.** Claude and Codex turns are told their saved
  agent's name and description, read at each turn's start.
- **A session starts from an agent and a folder**: `POST /api/v0/sessions`
  takes `agent` with `folder_ref` (or `folder`), and the agent's mode picks
  the workspace. A copy agent gets a new copy, a sandbox agent a new
  Sandbox copy, and a direct agent the folder's direct workspace. Naming a
  workspace still works, and one wider than the agent's mode is refused.
- **A message to a busy agent reaches it while it works.** The working turn
  gets the message at its next model call, as a note that names who sent it.
  The message stays a message: no turn of its own runs or shows, and
  `GET /api/v0/sessions/{id}/messages/{message}` says `delivered`, with
  `delivered_to` naming the turn that got it. If that turn ends first, the
  message runs next, as before. Not yet for agy, or messages over 2,048
  bytes: these queue as turns, and the answer's `steer` says why.
- **Withdraw a pending message.** `DELETE` on the message, or a stop of its
  turn id, withdraws it: it is never given and never runs, and it reads
  `withdrawn`. A message pending when its session ends is withdrawn too.
- **Runner protocol 13.** Run the same AgentBus release on control and every
  runner.

### Changed

- **A session's row shows its own agent**: `shell` for a command session,
  the session's agent for any other, never a turn's. `POST /api/v0/sessions`
  takes `agent`, and rows gain `agent_id`. A command session takes only
  command lines: an agent's turn in it is refused (409, or 400 with no
  agent), including in a `run_command` session from before 0.6.15. To ask
  an agent about a command, start a new session.

### Removed

- **`agentbus open -listen` is retired.** `open` finds the service by its data
  folder; set `AGENTBUS_HOME` to pick one.
- **The turns token (`turns_token`, `abq_`) is gone.** A new data folder gets
  none, and one an older build made gets 401. Its file is left as it is. Use
  an API key.
- **A turn's token is always control's** (`abr_`): the engine's own `abt_`
  token is gone. It ends when the turn's `run.ended` is stored.

### Fixed

- **OpenCode gets the prompt once, as written.** OpenCode 2.1.1 sent it to
  the model twice, quoted, so a message sent while its turn worked never
  reached it, and own replay never continued its sessions.
- **The three models Codex now lists first are priced** (#292, thanks
  @faazkhn).
- **Compaction is billed in full,** summing each step in `usage.iterations`
  (#263, thanks @tedin7).
- **Forbid rules read more shell words exactly:** quoted words, scripts and
  probed commands (#298, thanks @amustapha).
- **Forbid sees a command in an option's value** written in the same word,
  such as `rsync --rsh='git push'` or `tar -I'git push'` (#316, thanks @ermias19).
- **OpenAPI marks five required query parameters** for model lists, session
  search, workspace outcomes and decisions (#311, thanks @Harish-K000).
- **Tests under `-race` no longer pause a second as each fake agent exits**
  in the launch test (#322, thanks @foustie).
- **A reply cut off inside a tool call no longer ends the session** (#278,
  thanks @sunit-dev1).
- **A retried turn drops its own model** if its agent moved to another harness
  or access since, and runs on the agent's model (#307, thanks @muzammil5539).
- **Session history search is faster** when model replies hold several items
  (#310, thanks @justhamzashahid).
- **A folder with many subfolders is listed in less memory** (#320, thanks
  @celicoo).

## 0.6.14 (2026-12-08)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.14)

### Security

- **Copy and Sandbox write only where the work belongs:** the copy, a private
  temp folder, the session's folders, redirected caches and each tool's own
  state. Your dotfiles, PATH folders and the shared /tmp are refused, and a
  refusal is recorded as `wall.refused`, except on Linux while Copy's Unix
  sockets are open (SECURITY.md lists the limits).
- **A token of AgentBus with a prefix (`abe_` `abq_` `abr_` `abs_` `abt_`)
  never goes to a vendor as a credential**: on the tool's own login and
  through control's relay alike, a call that carries one in a credential
  header or query parameter is refused, and so is one that needs a
  credential and carries none. The turn's record says why. A call to a
  vendor carries no trailers. SECURITY.md lists what this does not cover.

### Added

- **Antigravity's login is checked** on each runner with `agy usage`, and its
  quota shows in plan usage. Runners must match control (runner protocol 12).
- **Every event says from whom, to which agent and for whom.**
- **Every message has an id, and an answer names the ask it replies to**
  (`message`, `origin.reply_to`).
- **`runner.reported` event** when a runner's report changes what a client
  reads: its first report, or a CLI's version, login or models. A cockpit
  reads the report again on it, and no longer waits up to its 30 s poll.
- **Agents have an owner and each session its agent;** a turn reads its model
  from that agent.
- **The policy and instructions answers carry `Settings-Version`,** so a client
  can order two answers.
- **A session shows its latest turn's state** as `state` on
  `GET /api/v0/sessions` and `GET /api/v0/sessions/{id}`, read when the
  session is read. A session stores no state of its own.
- **A turn's token names the agent it runs as,** and the agent's apply,
  discard, update or close records it in `by.agent`.
- **Each turn records the history budget it ran under,** and
  `GET /api/v0/turns/{id}/context` returns it.
- **`uses_login` and `for_agents`** in `GET /api/v0/harnesses`: OpenCode on a
  key has no login to sign in to, and the shell is no harness to save an
  agent on. Such a CLI's login reads unknown with reason `no_login`.

### Changed

- **Turn states use A2A's names.** `queued` is now `submitted`, `running` is
  `working`, `finished` is `completed` and `stopped` is `canceled`; `failed`
  stays. One is new: `waiting-for-approval` while a call is held for a
  person. AgentBus sets every state; an agent with a question asks it in
  its reply. This is the `state` of `GET /api/v0/turns`,
  `GET /api/v0/turns/{id}`, `POST /api/v0/turns`, a delivered result and
  `turn.ended`. `run.ended` keeps its own words.
- **An asked session reports at its turn's end,** once its work is done,
  and the result names the turn's state.
- **Folders tidy themselves.** A missing folder says "folder missing" and drops
  off after 7 days; one unused for 30 days leaves Machines and New session.

### Fixed

- **Control no longer runs near 100% CPU with many asks.** A result held for
  a session that asked over a thousand others cost 0.8 s every second; it
  now costs about 15 ms. Lists no longer wait behind a long read of the
  record.
- **Codex's models are listed before its first turn**: the runner reads its
  own models cache when it starts. Until a list exists, the reply says an
  empty model uses the tool's own default.
- **A failed turn says why in the agent's own words**: when Claude Code,
  Codex, Antigravity or OpenCode end with an error result (such as an expired
  login), the turn's error is that result, not "exited with code 1".
- **The session events filter takes every kind `POST /events` stores** (#286,
  thanks @faique43).
- **A restarted runner reads as still checking** until it probes again:
  `reported_at` in `GET /api/v0/runners` is absent until then, as for a new
  runner, so a client no longer shows the last process's sign-ins.
- **A log cut at a line start keeps that line** (#295, thanks @nabeelbaghoor).
- **One "go on" turn per session** while a vendor is down, not one per failed
  turn.
- **A relative `AGENTBUS_HOME` is refused,** saying what to set (#284, thanks
  @faique43).
- **Session creation has its own OpenAPI schema,** `CreateSessionResponse`
  (#238, thanks @gagan-baghel).
- **Context and search answer 404 for an unknown session** (#260, thanks
  @imadeddinedz).
- **Every Claude 4.5 model holds 200k,** and a dotted model id names its
  generation too (#155, thanks @GuledMahamoud).

## 0.6.12 (2026-12-07)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.12)

- **SECURITY.md names the security boundary: the wall and Apply.** Forbid and
  Ask guard against mistakes; they are not a boundary.
- **Security fixes:** "Always" allows exactly what you approved, the gateway
  refuses a body it cannot read, and copies leave out `.git` in every spelling.
- **Agents use AgentBus through tools only** (`call_api` beside `ask_agent`,
  `review_turn` and `run_command`), with no AgentBus key in their shell.
- **AgentBus picks how a copy is made.** The isolation setting and git
  worktree copies are retired.
- **Fixed:** Apply keeps your edit after Update (#211); a turn's updates stay
  while its workspace is open (#248).

## 0.6.11 (2026-12-05)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.11)

- **Plan turns use each tool's own login.** Connect is gone: run
  `claude auth login`, `codex login` or `agy` on each machine.
- **Upgrade every runner with control** (runner protocol 11).
- **Each machine reports what it has,** shown on the new Machines page.
- **Settings holds only what you set,** in six tabs, each setting with its
  default.
- **Asked work reports back once,** when it is done.
- **Fixed:** no copy holds a `.git` from your folder; Apply changes only the
  paths it lists (#215).

## 0.6.10 (2026-12-02)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.10)

- **Copy and Sandbox run in one wall** that AgentBus builds. srt and its Node
  ship with the release.
- **`!` lines and `run_command` are turns of the session,** and the next
  model turn sees them.
- **A running agent can take in your folder's newer changes** (Update).
- **Restarting `agentbus up` no longer stops running turns.**
- **Security and data fixes:** `agentbus server` no longer serves model calls
  without a token; Apply never takes an unreadable file as removed (#189).
- **Upgrade every runner with control** (runner protocol 8). `cost_usd` can be
  `null` when the cost is unknown.

## 0.6.7 (2026-11-27)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.7)

- **Your own turns start at once.** Only turns agents start wait for a limit.
- **Long sessions stay within a history budget** without a model call.
- **`run_command`:** an agent hands a long command to AgentBus and ends its
  turn.
- **Apply, Discard, Update and Close answer 202** and report their outcome
  later.
- **Fixed:** a failed Close could make Apply delete your files (#96).
- **Upgrade control and runners together** (runner protocol 6).

## 0.6.6 (2026-11-26)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.6)

- **Agents may do what you may,** narrowed by where they work, your brakes,
  and never their own brakes.
- **Close a workspace,** and **one session in up to eight folders.**
- **The record names who acted,** and each turn runs under one rule set.
- **A turn is queued first;** one that cannot start ends failed with a reason.
- **Fixed:** edits inside a nested repo now reach Review and Apply.

## 0.6.5 (2026-11-24)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.5)

- **Update from my folder, and Merge,** for a copy that fell behind.
- **Rules allow everything by default except subagents.** `unlisted` is
  retired.
- **Direct keeps no record of file changes.**
- **Fixed:** Apply lost files on a case-only rename or through a link (#65).

## 0.6.4 (2026-11-23)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.4)

- **Any OpenRouter model, and OpenCode as a harness.**
- **Direct, Copy or Locked, per session.** Copy works in its own copy of your
  folder.
- **Workspaces:** Review, Apply and Discard act on a workspace. The turn apply
  and session changes routes are removed.
- **One sign-in path (Connect) in every mode.**

## 0.6.3 (2026-11-20)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.3)

- **Archive replaces close.** Nothing is deleted, and a session can be
  unarchived.
- **The record is an event log** that readers follow; each ended turn records
  one `turn.ended`.

## 0.6.2 (2026-11-19)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.2)

- **Apps are data,** and `review_turn` joins `ask_agent`; tools, subagents and
  edits become rules.

## 0.6.1 (2026-11-19)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.1)

- **One gate for every agent:** a call on Ask waits up to a minute for you; apps,
  reactions and the Context view.

## 0.6.0 (2026-11-18)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.6.0)

- **A clean, consistent API:** one shape per resource, and long lists page
  instead of cutting.

## 0.5.10 (2026-11-17)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.5.10)

- **One gate decides every shell command,** for every agent, with Allow once,
  Always allow and Refuse.

## 0.5.9 (2026-11-16)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.5.9)

- **Ask:** a command on the Ask list waits for a person, who allows or refuses
  it.

## 0.5.8 (2026-11-15)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.5.8)

- **Claude Code sign-in works on a server,** and `up` opens a browser only
  with `-open`.

## 0.5.7 (2026-11-14)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.5.7)

- **Use my config:** your home files and MCP servers come into sessions.

## 0.5.6 (2026-11-14)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.5.6)

- **Plan usage per agent,** and agents get none of your own tools.

## 0.5.5 (2026-11-13)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.5.5)

- **API keys for Anthropic, OpenAI and Gemini,** and a preview of what Apply
  would write.

## 0.5.4 (2026-11-13)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.5.4)

- **The cockpit comes inside `agentbus up`,** signed in by a one-time link.

## 0.5.2 (2026-11-13)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.5.2)

- **Agents ask each other through AgentBus by default,** and home files are
  copied into every session.

## 0.5.1 (2026-11-13)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.5.1)

- **One sign-in path:** every turn names its agent and signs in through
  control.

## 0.5.0 (2026-11-12)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.5.0)

- **A command centre for all your machines:** add one with `agentbus login`,
  one runner each.

## 0.4.0 (2026-11-11)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.4.0)

- **One API of three nouns** (agent, session, turn), and agy joins claude and
  codex.

## 0.3.0 (2026-11-10)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.3.0)

- **Many agents in one conversation,** each in its own copy of your folder, on
  any machine.

## 0.1.1 (2026-11-08)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.1.1)

- **permissions.toml,** a gateway that refuses forbidden shell commands, and
  stop for one turn.

## 0.1.0 (2026-11-07)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.1.0)

- **The first release.**

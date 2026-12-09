# Changelog

One line per change. Each release's page holds the detail.

Changes not yet released are files in [changes/](changes/). They join this file
at release.

Versions 0.2.0, 0.5.3, 0.6.8, 0.6.9 and 0.6.13 were never released. 0.2.0 was
tagged but shipped as 0.3.0.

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

### Fixed
- **An overlay copy no longer records what git ignores as the turn's work** (#185). On Linux, where a
  Copy workspace is an overlay mount, a turn that ran `npm install`, `pytest` or `cargo build` put
  `node_modules/`, `__pycache__/` and `target/` into Review, and Apply wrote them into your folder.
  Apply also refused the whole turn when your own tools had rewritten one of those files meanwhile,
  so a real source edit was not applied. The copy now asks git which files are the work, as a Copy
  workspace on macOS does: a tracked file always is, and your `.gitignore` files, `.git/info/exclude`,
  `core.excludesFile` and the built-in list decide the rest. Like a Copy workspace, it needs git on
  your `PATH` to open, and it has no limit of 200,000 files. A session made before this keeps what it
  recorded; start a new session for the full effect.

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

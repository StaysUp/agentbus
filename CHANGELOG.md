# Changelog

One line per change. Each release's page holds the detail.

Changes not yet released are files in [changes/](changes/). They join this file
at release.

Versions 0.2.0, 0.5.3, 0.6.8, 0.6.9 and 0.6.13 were never released. 0.2.0 was
tagged but shipped as 0.3.0.

### Fixed
- **Session creation has its own OpenAPI schema** (#238). The `201` response from
  `POST /api/v0/sessions` now uses `CreateSessionResponse` in `/api/v0/openapi.json`.
  Regenerated clients may use the new response type name.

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

# Changelog

One line per change. Each release's page holds the detail.

Changes not yet released are files in [changes/](changes/). They join this file
at release.

Versions 0.2.0, 0.5.3, 0.6.8, 0.6.9 and 0.6.13 were never released. 0.2.0 was
tagged but shipped as 0.3.0.

## 0.7.0 (2026-12-17)

[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v0.7.0)

### Security

- **Command guard treats `git --exec-path=<dir>` as opaque** and scopes git's
  data-only options (`-m`, `-S`, `-e`) to the subcommands that take a value, so
  `git rebase -m --exec=...` cannot skip a `forbid` or `ask` rule.
- An allow entry of git and only its options, such as `git -C repo` or
  `git --no-pager`, no longer allows every git command (`git push --force`
  too). It allows nothing, and saving one to allow is refused with a reason
  that asks for the subcommand. In ask or forbid it still covers every git
  command, and "always" on a command it holds adds that command's own entry.
- **A revoked API key cannot write or keep streaming**: in-flight writes
  check the caller's key chain with the write and return 401 if revoked,
  and open event streams stop when their key or an ancestor key is revoked.
- Hide values after bare `--credential` and prefixed secret flags (such as `--github-token` and `--db-password`) in error text.
- **A key right after an escaped line break or space is hidden in the
  record**, as in a JSON error body, Go's `%q` or a URL (`\n`, `\u000a`,
  `%0A`, `%20`), the same as in the text unquoted. So is an AgentBus key
  there in tool output and kept bodies, and a secret known by its place:
  after `Bearer` or `Basic`, after a flag such as `--token`, after a name
  such as `password`, and under a header's name.
- **Credential headers returned by a vendor (including `Set-Cookie`) are
  remembered and hidden** in recorded events and kept bodies, leaving
  `Set-Cookie` attributes and ordinary headers untouched.
- **Kept finishes on disk** hide credentials before writing to `finishes/`.
- **A Copy or Sandbox turn can no longer replace a folder an agent's tool
  reads on its next start.** Codex's `.tmp*` names are no longer writable,
  and on Linux a writable name pattern covers regular files only, never a
  folder.

### Breaking

- **One route asks a machine to act.** `POST /api/v0/folders`,
  `POST /api/v0/folder-lists`, `POST /api/v0/folder-makes` and
  `GET /api/v0/folder-checks/{id}` are removed. Send
  `POST /api/v0/machine-actions` with `kind` `folder.check`, `folder.list` or
  `folder.make`, and read the answer at `GET /api/v0/machine-actions/{id}`:
  `queued`, then `done` with `result`, or `refused`. A typed folder's 202 from
  `POST /api/v0/workspaces` and `POST /api/v0/sessions` is now this shape.
- **Old stored tokens are no longer listed or removed.**
  `DELETE /api/v0/subscriptions/{id}` is gone, and `GET
  /api/v0/subscriptions` no longer has `left_at`. A token file Connect kept
  on control before 0.6.11 stays in the `subscriptions` folder of control's
  data folder. AgentBus never reads it. Remove it by hand if you want it gone.

### Added

- **Turns that an agent or AgentBus starts now have a time limit**, so a
  stuck one no longer holds its workspace until someone presses Stop. It
  is the new `[limits] max_minutes_per_agent_turn` setting, 180 minutes by
  default (0 turns it off). Your own turns have no limit, and
  `timeout_minutes` on a request is used instead. A turn past its limit
  ends failed and says so, and the agent that asked for it hears so.
- **The AgentBus icon shows in the browser tab** on every page agentbus
  serves itself: the docs, the page a build without the cockpit shows at `/`,
  and the page that opens the sign-in link.
- **`agentbus record compact` writes a smaller copy of the record.** With
  the service stopped, it writes `events.new.db` beside `events.db`. The copy
  leaves out transport copies and the search index, and keeps each call's
  large top values once. It then checks the copy against the record, event
  by event and call by call. `-runner` does the built-in runner's record, and
  leaves out the turns control holds whole. The record is never written.
- **It never fills the disk.** It stops before the disk's free space falls
  under `-floor` (2GB by default), measured as it writes, and removes what it
  wrote. A failed check or a Ctrl-C removes it too.
- **`agentbus record swap` puts the checked copy in place.** It runs only if
  both files are still the ones the check passed. The record stays beside it
  as `events.db.before-compact`, and nothing removes it.
- **`GET /api/v0/runners/{id}` reads one runner's report**, the same as its
  row in `GET /api/v0/runners`, which now also holds its `folders` and its
  report's `generation`. Runners, folders, harnesses and machine actions are
  listed under Machines in the API docs.
- **A Copy turn that hits its wall is told what was refused and what to use
  instead**: the refused write by its path, with `$TMPDIR` for a temporary
  file or the paths the turn may write for any other. A refusal the wall's
  report does not hold, such as a refused `ps`, lists where the turn may
  write, its own `$TMPDIR`, and where its own processes are listed.

### Changed

- **Control starts and lists faster on a large record.** A start's upgrade
  checks read only the events since the last start. The first session list
  after a start, and every turn list, read the replies' usage from an index
  instead of each reply. The first start of this build makes that index once,
  which on a record of a few GB takes some seconds.
- **The service log times each startup step** (`startup.step`, `startup.done`,
  `startup.first_fold`), so a slow start shows where its time went.
- **The record grows more slowly.** Control no longer keeps the copies a
  runner sends a call in (its manifest, and an older runner's whole top) once
  it has kept the call. The search index now covers only what search reads,
  and keeps no positions: on a test store it went from 628 MB to 9 MB. It
  rebuilds itself once after the upgrade. Old rows are not touched.
- **See the record's size.** `GET /api/v0/runners` has `record`: the disk
  its file takes, how many bytes it adds a day, the free space on its disk,
  and a warning naming the free space and the data folder when under 8 GB
  are free.
- **Stopping `agentbus up` says when turns are still running.** The built-in
  runner keeps them going without `up`, and Ctrl-C printed nothing, so it read
  as having stopped the agents. The line names how many run and how to stop
  them: start `agentbus up` again.

### Fixed

- **An Antigravity command that runs in the background is recorded with its
  real result.** A command longer than its wait showed agy's "Tool is running
  as a background task" placeholder as its output; it now gets the output and
  exit code agy reports when the task ends.
- **An Antigravity turn's context is measured against Gemini's 1M window.**
  The gemini adapter keeps no request body, so the view found no model and
  used the 200k fallback: a turn 30% full read 150%. The window now takes the
  model the reply names when the request is not kept.
- **"Always" on an interpreter running a script** (`python scripts/check.py`)
  adds that script, not the interpreter alone, which also allowed `python -c`
  or `node -e` with any code.
- **Whoever asks hears.** An agent's turn sent into a session another
  session opened now reports back to the asking session, so its result is no
  longer lost.
- **A workspace still being made says so.** `GET /api/v0/workspaces/{id}`
  names the folder check to wait on, or why it was refused, instead of only
  "no such workspace".
- **Claude Sonnet 4 and Opus 4 are assumed to hold 200k,** not 1M, when the
  id has no minor (`claude-sonnet-4-20250514`, `anthropic/claude-opus-4`), so
  own replay's history budget no longer overruns their window.
- **A claude session's second and later turns no longer fail** with "the
  first system message has no \"# Environment\" section". Own replay now
  reads the first system message in either shape Claude Code sends it: the
  bare heading, or each section wrapped in its own `<system-reminder>` block.
- **A change's diff and its line counts are git's own.** A file changed in many
  places, such as a lockfile with 519 lines added in 40 places, was shown as
  its whole middle removed and added again (+6202/-5683). The runner now asks
  the git in AgentBus's tools bundle for each diff, so the text and the counts
  are what `git diff` shows. A runner with no git says so on the preview
  (`diffs_why`) instead of showing a count.
- **Committed events survive a power cut or hard stop.** Each event is synced
  to disk before control or a runner acts on it.
- Permissions reject an infinite cost limit and name the setting to fix.
- Long folder names no longer break runner reports at a split UTF-8 character.
- **A body past 64 MiB is refused, not buffered whole.** A watched model
  request that big gets 413 and is sent nowhere, and the refusal is recorded
  under its turn. A vendor reply that big, a quota answer that big, or an SSE
  line that never ends stops the copy at the bound and fails that one call.
  Before, any of them could grow the gateway's memory until the process
  died, losing every turn it served.
- **Homebrew 7 install instructions** add `brew trust --formula
  staysup/tap/agentbus` before `brew install`.
- **A rule no agent can apply is refused when saved**, with a reason that
  names the rule, the agents and why: `tool:Edit` or `tool:Write` (did you
  mean `tool:edit`?), `tool:read`, `tool:subagent`, `ask` on `tool:edit`
  (no agent can hold an edit), and commands the guard reads as other words,
  such as `a && b`. Before, they were saved and did nothing. Rules saved
  before are kept, and the policy lists them in `not_applying`.
- **"Always" adds only what the approval showed.** An approval lists every
  rule an always adds, in `rules`. `git -C repo status` suggests
  `git status`, not `git`, and a command with an option before its
  subcommand suggests no rule.
- **A turn you started is no longer lost when your machine sleeps** (#183). If
  your machine slept, or control stalled, for more than half the 30 s lease
  while a turn ran, control found the lease run out the moment it woke and ended
  the turn `runner_lost`, though control and its runner both came back. Control
  now adds the time it was away to the lease of each attempt that still had one,
  as it already did when it starts. A runner that stops answering still loses
  its turn, and so does one whose own machine sleeps while control runs.
- **A message sent after a Discard is no longer given to the turn the discard
  drops.** With a turn still working, a message sent after a discard, update
  or close of the workspace was asked for went to that turn as a note: the
  discard then dropped what the turn did with it, and nothing ran afterwards.
  The message now waits behind it, as a turn does, and runs after the discard.
- **A note no longer breaks a Claude turn's history.** A note sent while
  Claude Code worked went after its own system message, so Anthropic refused
  the call. Claude Code then resent it in its older layout, and AgentBus read
  that as a compaction and sent the turn on without the session's history.
  Notes now go before that message. The older layout carries the history.
  A compaction needs the harness's summary. A refused call is never the next
  turn's history. Sessions that already hold the bad pair are read mended.
- **The record says when AgentBus changed a model call.** `model.responded`
  has `edited` (`notes`, `history`). A new `note.held` event says why notes
  waited for a later call.
- **`agentbus open` on a build with no cockpit** prints the sign-in code for
  the API, not a link to the page that says the cockpit is missing.
- **The API reference names every harness an agent can be saved on**: a saved
  agent's `harness` said "claude or codex", missing agy and opencode. The list
  is now built from the harnesses themselves.
- The OpenAPI document lists `submitted` among the states of
  `GET /api/v0/turns/{id}/diff` and `/record`, which give it for a turn no
  runner has started.
- **An OpenCode preview build is not refused as older than 2.** A build of its
  beta or dev channel says a version such as 0.0.0-beta-19507, which read as 0.
- **A failed usage check no longer repeats a plan reading**: the next check
  that says the same records nothing new.
- **A huge `put_away_after_minutes` no longer puts a copy away at once.** From
  about 124 million minutes the deadline overflowed, so a number meant as
  "never" came due immediately. It now waits as long as it can.
- **A turn starts on a busy machine.** Control's queue answered a runner's
  idle requests for work by taking its one write connection each time, and
  handed that connection to a random waiter, so a turn's start or heartbeat
  could wait behind them without limit. An idle request now answers from a
  read, and the write connection serves callers in the order they asked.
- **A session's next turn reads its conversation from the prompt cache**
  instead of writing it all again. The tool server keeps one name per
  session. Who asked for a turn now comes after the history as a note,
  never in the system prompt. Claude Code's header is the session's first.
- **A model call the vendor refused is never a session's history.** The
  next turn is built from the last call the vendor accepted, with a note
  saying what came after it.
- **A turn never runs on less history without saying so.** When the record
  lacks part of an earlier turn, the turn's context names that turn, and a
  `history.missing` event records it.
- **OpenCode turns are told who asked for them.** They had no place for it
  before.
- **A runner no longer keeps a second copy of control's record.** A runner
  now reads a session's earlier turns from control. Once control holds a
  finished turn whole, the runner removes it from its own store. From start,
  beside its jobs, it removes what older runners left, turn by turn, only
  where control lacks nothing. The file stops growing; shrinking it is a
  maintenance step. Runner protocol is 15; control still takes runners of 13
  and 14, which keep their stores.
- **A turn whose history cannot be read from control does not start.** It
  ends failed and says to check that the runner reaches control.
- **A runner frees its store of large turns again.** Control took 10 to 23 s
  to say what it lacked of a turn with thousands of events, past the runner's
  10 s, so the runner kept every large turn with "control could not be asked".
  Control now answers in a few queries, whatever the turn's size, and stops
  when the runner stops waiting. A turn kept for another reason now says which:
  control did not answer in time, could not be reached, refused the
  connection, or sent a reply the runner could not read. A runner trims only
  against a control of this version or later.
- **Searching a session finds what Claude sent a tool** under any key, such as
  an issue `id` or a `status`. Those were skipped, while Codex's calls were read
  whole (#393).
- **A harness's own side calls no longer read as the agent's reply.** A model
  call that offers no tools, such as Claude Code's auto-mode check of a
  command, is recorded on its turn with `side` on its events. It never ends
  the turn, is never the turn's reply or one of its answers, and AgentBus
  passes it on as the harness sent it. A cockpit can fold it under its turn.
- **A turn is no longer lost when control answers its start too slowly.** A
  runner that did not hear control's answer to a turn's start sends it again,
  and control now counts each one as a sign of life. Before, a turn whose
  start answers kept arriving too late ended `runner_lost` 30 s after the
  first start, though its runner never stopped calling.
- **A queued apply, discard, update or close that is stopped or revoked
  has an outcome.** Its `GET /api/v0/workspaces/{id}/outcome` answered 404
  for good. It now reads the failed outcome, like one whose runner was lost.
- **An asked workspace stopped before its turn started is put away**: a turn
  stopped while its copy was still being made left the workspace neither put
  away nor kept. `turn.ended` now names the job's workspace
  (`job_workspace`).
- **A long session keeps what you told a working turn.** A message sent to a
  session while its turn works is given to that turn as a note. Once the
  history budget summarised that turn, the message was gone from the
  conversation, and so were AgentBus's own notes to the turn. The turn's log
  in the summary now keeps both, for Claude, Codex and OpenCode. A turn that
  was given many, or that many command lines ran after, keeps the newest of
  each kind, and a line says how many earlier ones are left out, so its log
  stays small enough to keep.
- Tool approval previews keep whole characters before the ellipsis.
- **The runner's trim says why it keeps each turn**: one `history.kept` line
  per kept turn, and its summary counts them by why. A turn whose only events
  the runner never sends is now removed once control says it ended there.
- **A turn no longer stays open while its agent waits on a background job.**
  Claude Code and Codex end their turn with a result line. If the agent has
  not exited 10 seconds later, AgentBus ends it and what it started. The turn
  ends as the agent's result said, and its `run.ended` says `lingered`.
- **What a scratch `agentbus up` runs inside a turn now ends with that
  turn.** Its turns and commands carry the outer turn as `AGENTBUS_WITHIN`,
  so the outer turn's end and the process sweep stop them too.
- **A retried turn is found again, whichever API key sends the retry.** Since
  0.6.15, `POST /api/v0/turns` with the same `idempotency_key` and the same
  fields answered 409, "other fields", when the turn was started before the
  upgrade to 0.6.15, or when another of the person's API keys sent the retry.
  The retry now finds the turn the key first started and answers for it, as a
  retry through the first key does.
- Retrying `POST /api/v0/turns` with the same `idempotency_key` now reports
  `failed` when the turn timed out or its changes could not be saved.
- Automatic cleanup keeps unrecorded workspace edits, including after a runner
  stops mid-turn and on upgrade from older workspace snapshots. Discard resets
  those edits. A failed reset keeps the original files and checkpoints, and an
  interrupted replacement is recovered before the copy is used again.
- **`agentbus up` says when Copy and Sandbox can't run** on a machine, and
  why (for example, srt is not installed), as soon as that machine's runner
  finds it, not at the first failed turn. It says again when they can.
- **A turn's update that takes nothing in names the right files.** Only the
  files conflict markers cannot show are named as such. The other files
  changed on both sides are named as held back with them.
- Negative token counts no longer lower the price tier for long prompts.
- **On macOS a Copy turn records every write its wall refused.** Refused
  writes that reached the system log together were recorded as one, so a
  busy Mac could record few of a turn's refusals, or none. The wall now
  starts its command once it is reading the log.
- **A turn's record says when its list of refused writes may be
  incomplete** (`refused.incomplete` on its last `wall.refused`), when the
  wall could not read the system log whole. The turn runs as usual.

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

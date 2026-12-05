# Changelog

All notable changes to AgentBus. Full notes for each release are on the
[releases page](https://github.com/staysup/agentbus/releases).

## Unreleased

### Added
- **Antigravity's login is checked.** Each runner runs `agy usage` on its own probe schedule and
  reports agy as logged in, not logged in, or logged in with an account Google says is not
  eligible. A plan turn on a machine with an ineligible account ends failed and says so. The quota
  `agy usage` prints shows in the plan usage. Runners and control must run the same release
  (runner protocol 12).
- **The policy and instructions answers carry `Settings-Version`.** Every GET, PUT and PATCH of
  `/api/v0/settings/permissions` and `/api/v0/settings/instructions` sends the settings version its
  value belongs to, read with the value in one transaction. A client orders two answers by it; the
  ETag only says whether they differ. A write that changes nothing answers the current one.
- **Every message has an id, and an answer names the ask it replies to.** Control gives each turn's
  message an id (`m_…`) when the turn is asked for. `POST /api/v0/turns`, `ask_agent` and
  `review_turn` return it as `message`, and every event of the turn carries it. A retry keeps the id
  of the message it repeats. A result AgentBus delivers to the asker names the ask in
  `origin.reply_to`.
- **A turn's token names the agent it runs as.** An agent's apply, discard, update or close records
  that agent in `by.agent`.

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

### Security
- **SECURITY.md says what the security boundary is: the wall and Apply,** in Copy and Sandbox. The
  wall is early work and still being hardened. Forbid and Ask guard against mistakes and are not a
  security boundary: a program that runs other code can get past them. Getting a command past Forbid
  or Ask is welcome as a public issue or PR. The README and the API docs say the same.
- **"Always" allows exactly what was approved.** It never adds or removes a wildcard, and a tool
  approval records `tool:<name>`. A named allow now wins over a wildcard ask; Forbid still wins over
  everything, at the tool and the tool-method level.
- **The gateway refuses a request whose body it cannot read,** with fixed wording, instead of
  forwarding it.
- **Apply and snapshots leave out `.git` in every spelling the disk reads as `.git`:** case folded,
  and the characters HFS+ ignores skipped.
- **A turn inherits no `AGENTBUS_` variable from the runner's own environment.** Before, only a
  fixed list was dropped, so another `AGENTBUS_` variable set where the service started reached the
  agent. Shell commands already dropped them all.

### Added
- **Tools only.** Every harness gets the AgentBus tool server (`call_api` beside `ask_agent`,
  `review_turn` and `run_command`) through the harness registry, and no agent shell gets
  `agentbus-api` or an `AGENTBUS_*` variable. Antigravity reads it from a per-turn
  `.agents/mcp_config.json` in an `--add-dir` folder outside your files (0600, removed when the turn
  ends). A held `call_api` write is approved as `tool:call_api:<METHOD>`. A turn gets the tool
  server unless its policy forbids every tool (`tool:*`).


### Changed
- **AgentBus picks how a copy is made; the isolation setting is gone.** On macOS a copy is one
  clone of the folder. On Linux it is an overlay where the machine can mount one, else reflinks on
  xfs or btrfs, else a plain copy. This is what "auto" did. On its first start, control removes a
  stored isolation value from your settings and changes nothing else. An older permissions file or
  client that still sends `isolation` is read with it left out. On Linux an overlay copy has no
  Discard or Update yet, so a Linux machine that used `isolation = "copy"` for them loses them for
  now.
- **The git worktree method is retired.** A workspace an older version made as a worktree keeps its
  changes: you can still apply them and close it. A new turn in it, a copy made from it, a Discard
  and an Update are refused, with words that say so. Start a new session for further work.

- **A watch tick follows the live set (#219).** It reads the record once per team and routes each
  turn end only to the ons that watch its session. A done-on that has reported and holds nothing is
  not read again until its session gets new work. Delivery stays exactly once for `done`, `every`
  and `none`.

### Fixed
- **Apply keeps your edit after a turn takes in your folder (#211).** A turn's update_files is
  recorded when the turn ends. An apply made while that turn ran could then write an earlier turn's
  file again over your later edit. Now a workspace is not applied or previewed while one of its
  turns has called update_files and not ended: the answer is 409, and one apply once the turn ends
  carries its work and the earlier turns'. update_files answers 409 while an apply of the workspace
  runs, and the agent calls it again once it ends.
- **A turn's update_files changesets are kept while its workspace is open (#248).** They were
  removed an hour after the turn, and every Preview and Apply of the workspace failed then. A turn
  from 0.6.10 or 0.6.11 gets them back from the record at start, if they are still in the store.
- **A refused command no longer changes how the rest of the turn is replayed (#247).** After a
  guard refusal, the gateway now changes only the refused call and its output in each later
  request. Before, it sorted every key of the request, so replay took the rest of the turn for
  another thread and dropped the earlier turns' history from it.

## 0.6.11 (2026-12-04)

### Upgrading: log in to your tools

Plan turns now use each tool's own login. Before, you pressed Connect once and AgentBus kept a
token for every machine. Now each machine uses its tools' own logins, as your terminal does.

1. **Log in on each machine that runs plan turns.** Run `claude auth login`, `codex login`, or
   `agy` and log in. Do it on this machine, and on every machine that joined this one. The
   Machines page shows each tool on each machine: Logged in, Not logged in, or Unknown.
2. **Connect is gone.** Its button and its routes are removed. A plan turn on a machine where its
   tool is not logged in ends failed, with one sentence that says what to run there. On a machine you
   cannot log in on, such as a server, give the agent a key in Settings, Keys instead.
3. **Old token files are left for you.** Tokens connected before are never read again. Nothing
   removes them on its own. Settings, Keys lists each one with its date. Press Remove to delete it,
   or `DELETE /api/v0/subscriptions/{harness}`.

Keys work as before. The Settings tab Subscriptions is now Keys. A machine joins a control with
`agentbus join URL`; `agentbus login URL` does the same.
4. **Upgrade every runner with control.** Runners now report what their machine has, on runner
   protocol 11. A runner on another machine still on 0.6.10 is refused work, and its row on the
   Machines page says why, until it runs 0.6.11 too.

### Added
- **Remove a token file Connect left.** `DELETE /api/v0/subscriptions/{id}` removes the token
  file a Connect kept on control for that tool, and agy's home kept beside it. It is the only thing
  that removes one: the Keys tab's Remove calls it. Nothing else is touched, and turns are not
  affected.
- **`agentbus join URL`** is the name of the command that makes a machine a runner of a control.
  `agentbus login URL` does the same. Its messages, the usage and the API docs say `join`.
- **A turn whose model's vendor could not be reached goes on once it can be.** When a turn fails
  and its last model call made no connection to the vendor (a DNS outage, no route), AgentBus starts
  a turn in the same session that goes on with the work, after 1 minute, then 2, 4 and 8, then every
  8 minutes, up to 8 tries. Its model reads what the failed turn was asked and did, so a delivered
  result it never read is read then. Its origin is `retry`. An agent that asked for the work hears
  once: the result once the vendor is back, or, after the last try, that the tries stopped. Before,
  the 2026-12-03 outage stopped every agent's work until a person noticed.
- **The Machines page.** The cockpit's foot navigation has a Machines page (`/machines`): each
  machine, what it reports, its turns at once, and the queue. `/runners` opens it.

### Changed
- **The tool's own subagents are off in Copy and Direct too.** They were already off in Sandbox.
  Now Claude Code, Codex and OpenCode start no subagents of their own in any mode. To have an agent
  ask another, use `ask_agent`. Antigravity has no way to turn its subagents off: each of its turns
  says so on its `turn.started`. No setting changes this. A `tool:subagent` rule saved before is
  taken out of the lists on upgrade; one typed later is kept and does nothing. Codex's ChatGPT apps
  and plugins stay off, as before. `GET /api/v0/harnesses` lists what each tool has off
  (`always_off`).
- **Plan turns now use each tool's own login.** A turn on a plan (access `subscription`) uses the
  login of Claude Code, Codex or Antigravity on the machine that runs it, as the tool does in a
  terminal. Log in there the tool's way (`claude auth login`, `codex login`, or run `agy`), on each
  machine that runs plan turns, or give the agent a key. Control holds no personal login: it adds no
  token to a plan call, renews none, and runs no CLI to list a plan's models (those come from the
  runners' reports, or the tool's fixed list). An own-login turn runs in the real home of the
  runner's user on every runner, and its Copy or Sandbox wall leaves that tool's login files
  readable. AgentBus's data folder stays hidden from every turn. A turn on a key works as before.
  A plan turn on a machine whose report says the tool is not logged in there ends failed with one
  sentence that names the machine and the login command, such as "Codex isn't logged in on
  build-box. Run `codex login` there, or give this agent a key." A report that cannot tell lets
  the turn start. OpenCode's own login stays unusable: give it a key. A session whose earlier turns
  ran in a clean home of its own continues in the real home, and gets its earlier turns from
  AgentBus's record rather than the vendor's resume. On its own login a Claude Code turn ignores
  `ANTHROPIC_API_KEY` and `ANTHROPIC_AUTH_TOKEN` set where AgentBus started, so a key meant for
  another gateway never goes to Anthropic. On its own login a Codex turn uses Codex's built-in
  OpenAI provider, whatever its `config.toml` selects, so its calls go through AgentBus. Plan usage
  is read from those turns' replies, per account (or per machine for a tool that names none), and
  shows each reading's runner. The runner sends the request and reply bodies of those calls to
  control with the turn's events, every credential it handled hidden, so `GET
  /api/v0/turns/{id}/calls/{exchange}` on control shows them. **The runner protocol is now 10**:
  run the same release on control and every runner.
  **Token files connected before are left for you to remove.** AgentBus never reads them, and
  never removes them on its own. `GET /api/v0/subscriptions` lists each one as `left_at`, its
  file's date, and `DELETE /api/v0/subscriptions/{id}` removes it when you ask. They are in the
  `subscriptions` folder of control's data folder, with agy's home beside agy's.
- **The words for access.** An agent's access to its own login is labelled by the tool: "Claude
  Code's own login", "Codex's own login", "Antigravity's own login" (the access value stays
  `subscription`). A message about a key says where to set it: "in Settings (Keys)".
  `GET /api/v0/harnesses` says "logged in" for a tool's own login.
- **Turns at once belongs to each machine.** How many delegated turns (turns agents started) a
  machine runs at once is stored once, on its row on control, and set with
  `PUT /api/v0/runners/{id}/turns-at-once` (null returns it to the default). Nobody has to set it:
  by default it is half the machine's CPUs, at least 2 and at most 8, from the runner's own report
  (`inventory.cpus`). A change holds for the next take, with no restart, and a runner's beat no
  longer changes it. The setting `limits.max_delegated_at_once` and the runner's `-capacity` flag
  are retired into it: `-capacity` still starts the runner, says it is ignored, and changes
  nothing. On the first start each machine keeps the number it ran: the smaller of the old setting
  and its `-capacity`, where either was set; with neither, it takes its default, so a machine on
  the old default of 8 may now run fewer at once (5 on a 10-core Mac). A machine that joins later
  takes its default, not the old setting. `GET /api/v0/runners` no longer has a list-wide
  `delegated.at_once`, and a waiting machine no longer lists a capacity.
- **The three count limits are retired: Depth, Turns per request and Turns per request tree.** From
  11-23 to 12-01 every refusal they gave blocked real work, and none stopped a loop. On 12-02 the
  1000-turn tree limit stopped builders from getting their reviews. Cost per request tree stays. On
  the first start, a stored `limits.max_depth`, `limits.max_jobs_per_turn` or
  `limits.max_jobs_per_tree` leaves the stored policy; a body or file that still holds one is read
  with it left out.
- **The history budget is a policy key, `context.history_budget`.** The compaction document and
  its two routes (`GET` and `PUT /api/v0/settings/compaction`) are gone. On the first start, a
  stored `budget` moves into the policy, unless the policy already sets it; the old document stays
  on disk, unread. The four compaction points (`claude`, `codex`, `opencode`, `gemini`) are no
  longer settings: they only labelled the context view, which now shows each harness's built-in
  point. `gemini` named no harness and is gone.
- **`isolation = "none"` is retired.** Whether a session runs in a copy is its own mode. A stored
  `none` reads as `auto`; a new one is refused.
- **The old switches `agent_api.tools`, `subagents` and `edit` in a PUT or PATCH body write no
  rule.** They are left out, as every retired key is. The rule lists are written only as lists.
- **A `forbid` left out of a PUT is the default list,** whatever `allow` holds. Before,
  `tool:subagent` in `allow` made a left-out `forbid` empty.
- **Asked work reports back once, when it is done.** A session a turn opens (`ask_agent`,
  `review_turn`, `run_command`, or `POST /api/v0/sessions` with a turn's token) no longer wakes its
  opener on every turn. A turn that ends while the session still has something of its own in flight
  (a turn queued or running, a result delivered into it and not yet read, an ask, review or command
  it started that has not come back) sends nothing. Once nothing is in flight, the opener gets one
  message: the latest turn's result, failed and stopped turns too. The opener may choose otherwise
  per ask: `report` on `POST /api/v0/sessions` and on `ask_agent` is `done` (the default), `every`
  (each turn, as before) or `none` (read the record). `POST /api/v0/ons` takes `report` `done` or
  `every`. An on registered before this release keeps reporting every turn, as it did.
- **Each machine reports what it has, and control reads only that.** A runner reports its tools
  (installed, version, logged in), its folders, how it makes copies and why when it falls back,
  and its own default for turns at once. Control keeps no list of its own. A path you type for a
  new workspace is checked by the machine that holds it, so `POST /api/v0/workspaces` on a path
  answers 202 and the workspace appears once the check is done. With more than one machine online,
  name the machine.
- **Settings holds only what you set.** Its tabs are Sandbox, Agents, Limits, Context, Keys and
  Advanced, each at its own address (`/settings#keys`). Machines moved to its own page. Each
  setting shows its default.
- **Copies cost less.** Opening a copy and each run_command's fork write far fewer files: on a
  folder of 100,000 files, a fork went from 51 s to 24 s and from about 200,000 file events to
  under 100.

### Fixed
- A vendor's refusal can quote the key it was sent. AgentBus now hides known keys in the error
  text and other vendor and tool text it writes to its record and kept request bodies. SECURITY.md,
  "How keys are hidden in the record", lists the exact rules. Reported privately by umar418.
- **No copy holds a `.git` from your folder, at any depth.** A git worktree or submodule inside
  your folder kept its `.git` link in a copy, so a commit there could move your real branch, and an
  overlay copy could carry a nested `.git` into your folder through Apply. Every copy's top now
  gets a repository of its own, nothing below it carries one, and turns and commands get no `GIT_*`
  variable from the runner. A copy made by an older version is cleaned when next used, or nothing
  runs in it.
- **Apply changes only the paths it lists (#215).** A permission change on a file with other
  hard-linked names changed them all. Apply now replaces just the listed name.
- **The Apply preview shows a mode change (#214),** such as `0644` to `0755`, so two changes that
  differ only in mode no longer look the same.
- **Two distant edits in one file show as two hunks (#209)** in the Apply preview, not as the whole
  file rewritten. Thanks to jay23606.

### Removed
- **Connect.** Its routes are removed: `POST`, `GET` and `DELETE
  /api/v0/subscriptions/{id}/connect`, and `POST .../connect/input`. So are the fields
  `connected`, `renews` and `expired` of `GET /api/v0/subscriptions`. Each CLI's own login is used
  instead. Old token files are left for you to remove. `DELETE /api/v0/subscriptions/{id}` stays,
  and now only removes the token file a Connect left.

## 0.6.10 (2026-12-02)

### Added
- **A running turn can take in its folder's changes.** When another workspace applies into the
  same folder, each turn running in a copy of it gets a note at its next model call: "Your folder
  changed: N files (...). Call update_files when you are ready." Nothing is written into the copy
  until the agent calls `update_files`, a new tool with no inputs (`POST /api/v0/updates`). At the
  agent's next model call, while it waits for the model, its runner saves the agent's files as they
  stand, merges the folder's changes in, and writes the result. A line both sides changed gets
  conflict markers. A note in that call says which files came in and which have markers. The
  turn's own changes never include the folder's: they are its edits before and after the merge, and
  a conflict it resolves counts as its edit. The merge is written file by file, and never over a
  change made since the agent's files were saved, such as one by a command the agent left running.
  No file is written over in place: each new file is put in place by an atomic swap (`renamex_np`
  with `RENAME_SWAP` on macOS, `renameat2` with `RENAME_EXCHANGE` on Linux), and the file it
  displaced is then looked at, its exact mode too. A file found changed, in content or in mode, is
  joined with the folder's where both are text, under the conflict markers Apply refuses. What a
  file held when it was replaced at the very last moment is saved in the copy's private git, never
  as a file, so Apply cannot carry it into the folder. The note gives that text itself, up to
  64 KiB; the next `update_files` answer gives a longer text in full and other content in base64, up
  to 1 MiB. Nothing the agent reads names git or the private git's place.
  New files are staged outside the copy, and displaced files land there, so nothing of AgentBus's
  own is ever a file of the copy and a long file name gets no longer. A finish of an update that
  stopped never goes on from where it stopped: it drives every path of the merge to the merge's
  state again, and its answer is the merge's full result, whichever call or start finishes it.
  Every path a write leaves as it was (a folder in the way, a nested repository, a file changed
  while it wrote, a file whose content was replaced and kept) goes on the turn's end with what it
  held, and Apply refuses it by its marker check until a turn changes it, so what an update could
  not combine is never applied as the session's own work. A path the copy refuses to change (a
  folder the agent made read-only, say) is left and named the same way, and its mode is never
  widened. A turn whose updates name more files than its end can carry (about ten thousand) ends
  failed and says so, rather than leave one out. The runner asks control for an
  `update_files` ask at every model call of a turn in a copy, and makes one still open when the
  agent ends, before the end checkpoint.
  A workspace with several folders gets one note per folder that moved, naming the folder and its
  files as its copy holds them, and `update_files` takes in every folder that moved.
  Two limits: `update_files`
  expects no other process of the turn to change files while it runs, so a change made at the very
  moment of a swap can be undone or left out of the note; and, as with `git checkout` and editors,
  a process the agent started that still holds a file open keeps writing to the old file, and such
  a write is lost. The tool's description tells the agent to stop its background processes first.
  A copy on a disk without the swap (NFS, say), or whose staging folder is on another disk, gets
  no update during a turn, and the note says so; Update between turns still works there.
  The merge is recorded as a `workspace.updated` when the turn ends, so the next Apply writes only
  the turn's work; a turn whose merge cannot reach control ends failed and says why. What a merge
  did is kept in the copy's own record, so a runner that restarts still reports it. A merge that
  stops part way is finished forward at the next update, the turn's end or the next turn's start.
  Between turns, Update works as before, except that an Update queued behind a running turn now
  reads its merge base when it runs, so it merges from the folder as that turn last took it in.
  Every update, in a turn or between turns, merges from the folder as the newest merge recorded in
  the copy read it, so a merge whose answer was lost (a stopped write finished later, a conflict
  that answered first) never brings back a change the person undid; after an Apply of a merge,
  the next update starts from that merge. An Apply resolves only what it was planned against (the
  update in force, its conflict markers, the paths updates left), and `workspace.applied` records
  it as `against`: an update a running turn recorded meanwhile still stands, so its markers and
  paths still block the next Apply. In-turn updates run AgentBus's own git, as the rest of the copy
  does. A copy that can never take an update (an overlay, a git worktree) says so in plain words,
  and no longer asks the agent to call again.
- **Sandbox, the third way a session runs (it was named Locked).** A Sandbox session works in its
  own copy, inside the wall, as a Copy session does, and its turns run under your permission rules:
  Allow, Ask and Forbid for commands and tools. A Copy session has no rules. Make one with
  `"mode":"sandbox"` on `POST /api/v0/workspaces`; `mode` is `direct`, `copy` (the default) or
  `sandbox`, and the older `sandbox` true or false is still read. A workspace and a session now
  show `mode`. A Sandbox turn records the wall level `sandbox` and goes only to a runner that lists
  that level; any other runner refuses it and says why. An agent working in a Sandbox workspace
  can make only Sandbox workspaces, so the rules follow its work. Not in yet: hidden secrets, a
  home of its own, a network allow-list, Docker and ssh-agent closed, and git push held until
  Apply. Until then the Sandbox wall is the same as Copy's. In the wall each agent's own sandbox
  is off, as in Copy, but its own permission checks stay on: Claude Code gets no
  `bypassPermissions`, OpenCode and agy map your rules as they do outside a wall. Codex keeps
  edits forbidden only with its own read-only sandbox, which cannot start in the wall, so a codex
  Sandbox turn whose rules forbid `tool:edit` is refused and says why.
- **Each runner checks for the wall and says what it found.** The wall is srt (sandbox-runtime)
  0.0.83. A runner tests it for real: it lets a shell inside the wall write one folder, then
  checks that a write next to it was refused. `GET /api/v0/runners` shows each runner's `wall`:
  the srt version, or why it cannot build a wall. `install.sh` installs srt next to agentbus,
  locked by `packaging/srt/package-lock.json`. srt needs Node.js 22.12 or later, and on Linux
  bwrap, socat and ripgrep.

### Changed
- **Direct no longer applies permission rules.** Allow, Ask and Forbid apply only in Sandbox. A
  Direct session works in your folder like your terminal: nothing is held for you and nothing is
  refused by a rule, from its next turn. Use Sandbox for a session that should ask first. The
  agent API rules (`agent_api`) and the limits still apply everywhere.
- **In Direct, the default `tool:subagent` forbid no longer applies, so subagents run there.** Nor
  does a `tool:*` forbid, so AgentBus tools are on in Direct. Use Sandbox to keep either off.
- **run_command runs on a copy of your files as they are when you call.** The tool, its inputs
  and its answer are the same, and the result comes back as before: the command, how it ended, its
  exit code and the end of its output. It now runs at once, as a turn of the new `shell` agent (no
  model: its prompt is one command line) in a workspace made from your copy at the call, so it never
  writes in your copy and your turn's later edits never reach it. What it left running ends with it.
  In a direct workspace it runs in the folder itself. A shell turn runs only in a new session. Its id is the shell turn's (`t_...`): stop it with
  `POST /api/v0/turns/{id}/stop`. The same refusals hold: only an agent's turn may run one, it never
  gets more than that turn may do, and your command rules decide its line.
  `POST /api/v0/workspaces` takes `from` with no checkpoint, from a turn token, to record that
  turn's copy as it is now, inside the call. `POST /api/v0/turns` takes `timeout_minutes`.
- **Every Copy turn runs inside one wall, for every harness.** AgentBus builds it with srt and puts
  it around the whole agent: its shell commands, hooks, MCP servers and file tools are all inside.
  Claude Code, Codex, agy and OpenCode get the same wall. Before, agy and OpenCode had none. Copy
  protects your code. Processes in the wall can write anywhere except your own folders and
  AgentBus's data folder. The turn's own copy, cache and home are the exception. srt's own rules
  still apply in the copy: no writes to `.git/hooks`, `.git/config` or shell rc files. The network
  is open, and so are Docker and ssh-agent. Your setup is there as usual. Writing to your own cache
  folders is the accepted trade-off. Sandbox will protect them. Each tool's cache
  still goes to the session's own cache by default, so Close removes it.
- **Copy has no permission rules.** Inside the wall, nothing waits for a person. The agent API
  rules (`agent_api`) still apply.
- **The vendor sandboxes are off in Copy.** Claude Code gets `sandbox.enabled: false` and Codex gets
  `--sandbox danger-full-access`, since one sandbox cannot run inside another. The Claude Code
  sandbox block, its network allow-list and the gateway's copy guard are gone. Direct turns are
  unchanged.
- **A Copy turn needs a runner with the wall.** Control sends it only to a runner that reports
  `copy` in its `wall.levels`. A runner without srt refuses it, and the turn ends failed with the
  reason. Each turn's `turn.started` records its `wall`: the level, srt, and the SHA-256 of its
  settings. A Copy job queued by an older build needs the wall too.
- **run_command from a Copy turn runs in the wall.** Its shell turn runs in a copy made from yours,
  so it is a Copy turn itself, inside the same kind of wall.
- **The wall checks its own settings before it starts.** It reads the settings it is about to hand
  srt, and refuses to start unless your folders and AgentBus's are not writable under them, by
  their real paths. A home that is the data folder (`AGENTBUS_HOME=$HOME`) is refused that way.
  It accepts only the exact settings AgentBus builds: any other field or value refuses the wall,
  and so does a path holding `*`, `?`, `[` or `]`, which srt reads as a pattern.
  A start-up message of the wall itself, which can name paths, is replaced by one fixed line, and
  srt's own output (its `SRT_DEBUG` lines too) goes nowhere.
  Your registered folders are always refused whole. A folder that is not there yet is refused by
  its real path, however many of its parents are missing. A registered folder is never left out by
  its name: a copy made by 0.2 that is still registered outside this machine's copy folders counts
  as a project. A command that cannot be started inside the wall is one fixed line too:
  inside the wall `agentbus` itself starts it, by a plain execve, so a file that is not a program
  is never handed to a shell.
  On Linux a runner now tests, in the wall as built, that a command cannot make a user namespace
  (with one it could undo the wall). Where it can (bubblewrap older than 0.8, or setuid), the
  runner closes Unix sockets in its Copy walls, so Docker and ssh-agent do not work in Copy on
  that machine; it says so when it starts, and `GET /api/v0/runners` lists `wall.no_sockets`.
  Where that does not hold either, it runs no Copy turn. The probe needs `unshare` (util-linux).
  The agent's output goes straight to the runner and never through the wall's launcher, so none
  of it is lost when it is read slowly, and nothing the wall prints as it starts can reach the
  record. A runner's probe passes only when its check ran to its end, and each Copy turn's wall
  is built in the shape the probe named when the runner took the turn. Node.js starts the wall
  with a short fixed list of variables (the agent still gets its whole environment), and the
  probe works in a temp folder with a space in its path. On Linux the runner hands srt bwrap, socat
  and ripgrep by absolute paths found outside every copy, so a relative entry in its `PATH` never
  runs a program a turn wrote into its copy; a runner that cannot find them that way runs no Copy
  turn. A continuation of a Copy workspace runs in the wall whatever build queued it. A registered folder is left out of the wall's list only
  when its real path is inside a copy folder.
- **Inside the wall the agents ask nothing.** Claude Code runs with
  `--permission-mode bypassPermissions`, agy with `--dangerously-skip-permissions`, and OpenCode
  allows every tool. The wall still refuses writes to your folders.
- **New copies go beside the data folder.** A runner makes new copies and their caches in
  `<data folder>-copies` (`~/.local/share/agentbus-copies`), so a Copy turn's wall refuses every
  write to the data folder. A copy opened before stays where it is until it is closed.
- **Codex runs in the Copy wall on macOS.** The wall lets processes reach
  `com.apple.trustd.agent`, which macOS uses to check TLS certificates. Codex, gh and Go programs
  need it.
- **`POST /api/v0/commands` is removed.** It, `GET /api/v0/commands/{id}` and
  `POST /api/v0/commands/{id}/stop` answer 410 with one line saying what to use: the `run_command`
  tool, or a turn of the agent `shell`, read and stopped as a turn. A command queued before the
  upgrade still runs and its result is still delivered, but it can no longer be read or stopped by
  its `c_` id.
- **A retried run_command answers with the command it first made.** It was refused with 409.
- **An on watches a session, not one turn.** `POST /api/v0/ons` takes
  `{"event":"turn.completed","filter":{"session":"S"}}`. Every turn of S that ends from then on has
  its reply delivered to a session, your own by default. It stays until you remove it. So a
  coordinator that watches a builder's session hears each of its turns, including the later turn
  that carries a review the builder asked for. A turn token may watch and deliver only within its
  reach. An on may not deliver in a circle (409). A second on for the same pair returns the first.
- **ask_agent and review_turn register that on themselves.** Each opens a session, registers an on
  over it for the asking session, then starts the turn. The result of any later turn of that session
  comes back too. You no longer need to register an on by hand for each review.
- **Registering an on is free; what it delivers counts.** Each turn an on delivers is a turn the
  on's maker asked for, counted under Turns per request and Turns per request tree. It stays at the
  maker's level under Depth, since depth counts asking, not hearing back: a builder at the default
  Depth of 2 can ask for a review, hear back, and ask again. So a chain of ons stops where a chain of asks does. One delivery stays free: your
  own turn hearing back in the session you started, so a coordinator's ons and results no longer
  use up its tree. A delivery past a cap is not made; `delivery.refused` in its session says why.

### Fixed
- agentbus server no longer serves model calls on control's own address; a model call no longer
  starts a turn of its own. Your own `claude` or `codex` pointed at agentbus server's address now
  gets 404: send it as a turn, which a runner runs, instead. Reported privately by Junaid Mehmood.
- **A turn runs when agentbus starts with ANTHROPIC_BASE_URL set** (#208). The Claude desktop app
  and Cursor set it, and every Claude turn was refused on turn one. AgentBus always points the
  agent at its own gateway, so the value redirected nothing. Now no turn is refused for a
  harness's endpoint variable (`ANTHROPIC_BASE_URL`, `OPENAI_BASE_URL`, `CLOUD_CODE_URL`,
  `OPENCODE_CONFIG_CONTENT`), and the service's own value of it never reaches the agent.
- **Your command rules now apply to the command `timeout` runs.** The gateway read
  `timeout 60 git push` as one command named `timeout`, so Forbid did not refuse the push and Ask
  did not hold it. `timeout` is now unwrapped like `sudo`, `nice` and `env`, and the command after
  its duration is decided. Its options are read the way `timeout` reads them: `-vs TERM`, a
  shortened `--sig KILL`, and options after the duration, which uutils `timeout` (Ubuntu's
  `/usr/bin/timeout`) accepts. When the word in the duration's place does not read as a duration,
  every run of words after it is decided too, so a command it hides is still found. The options of
  `sudo`, `env` and the other wrappers are read the same way, so `sudo -iu root git push` is a push.
- **A Claude turn whose prompt names a file no longer fails at once.** When a prompt names a file
  in the folder (`@path`, as each CodeRabbit review comment does), Claude Code (seen on 2.1.333)
  puts that file's read in front of the prompt, partly in a user message of its own. Replay did not
  know that layout. It refused every request of such a turn ("a request came before the turn's main
  thread's first one"), and Claude Code exited 1 within seconds. Replay now reads every user
  message before Claude Code's system message as the person's message. The history goes in front
  of the prompt as before. The file's read is not carried into a replayed request; the model
  reads the file itself if it needs it. The one exception: a history that has none of Claude
  Code's context (its first turn never reached the model, or it opens with a `!` line) gets the
  new request's context, and the read goes in with it.
- **A Copy session can no longer read AgentBus's data folder.** Its wall hid only the agent's own
  login file, so a command could read the owner token there and use it to act as you: apply its own
  work past Review, or read the stored sign-ins. The wall now hides and denies the data folder
  whole, files made in it later included. Docker still runs outside the wall. Session homes and the
  API client moved beside the copies, and the settings upgrade's backup into the data folder. A Copy
  session opened with 0.6.7 or earlier must be closed and started again.
- **A cost no one knows reads unknown, never $0 (#94).** A call to a model the price table does
  not hold, a reply with no usage, or a partial vendor cost of $0 used to record `cost_usd: 0`
  beside `cost_complete: false`. Now the record leaves `cost_usd` out of that `model.responded`,
  and a turn's, a session's and a turn summary's `cost_usd` is `null` when it is incomplete and
  nothing in it has a known cost above $0. A complete $0 still reads 0, and an incomplete cost
  above $0 is still a lower bound. `GET /api/v0/turns/{id}/calls` leaves a call's `cost_usd` out
  by the same rule, also for calls recorded before this change. **Clients must accept `null` for
  `cost_usd`** on a turn, a session and a turn summary: it was always a number before.
- **A finished turn always reaches the session that asked for it.** A session an agent's turn
  opens with `POST /api/v0/sessions` now reports to that turn's session: each of its turns that
  ends is delivered there, however it was started. Before, only `ask_agent`, `review_turn` and
  `run_command` set that up. A turn started by hand with `POST /api/v0/turns`, or a review's result
  delivered into a builder's session, ended and nobody heard. It is an on over the session, listed
  by `GET /api/v0/ons`, and the opening turn may remove it. A session the person opens reports
  nowhere new. Because the session now reports back, an on that delivers the opener's own replies
  into it is a circle (409): remove the on it reports through first.
- **Your command rules now apply to a command Claude Code runs with its Monitor tool.** Claude
  Code's docs say Monitor runs a shell command in the background under Bash's permission rules, and
  a Sandbox turn starts with the whole Bash tool allowed, so the gateway was the only gate, and it
  read only Bash calls. A command in a Monitor call skipped it: Forbid did not refuse it, Ask did
  not hold it, a command on no list was not held, and Review did not list it. The gateway now reads
  the command of Bash and Monitor from one table. A Monitor watch of a WebSocket runs no command
  and is left alone.
- **A shortened session keeps its standing rules.** When the history budget summarised a Claude
  Code session's first turn, the summary also replaced the context Claude Code puts in that
  message: `~/.claude/CLAUDE.md`, the memory index and the repo's `AGENTS.md`. The session then ran
  without them. Every step now keeps that context byte for byte at the front of the first message,
  as it already kept codex's context items and OpenCode's system message. A session that already
  lost it gets the fresh process's copy back on its next turn. `history.shortened` carries
  `head_tokens`, the size of what is never shortened. `tools/budgetcheck` shows per turn whether
  the context is still there.

### Removed
- **The on over one turn, and `delivery` on `POST /api/v0/turns`.** Both answer 410 with a message
  saying what to send instead: register an on over the session first, then start the turn. A
  command's result (`POST /api/v0/commands`) is still delivered by an on over that command, which
  control registers; `GET /api/v0/ons` lists it with `turn`, as before. An on over a session is
  listed with `filter` in place of `turn`.

### Changed
- **Restarting `agentbus up` no longer stops running turns.** `up`'s built-in runner is now a
  process of its own, started by `up`, as a runner on another machine is. Stopping `up` (Ctrl-C, or
  a restart to upgrade it) leaves the runner and its turns running. They finish and reach the
  record once `up` is back, after a few seconds or after minutes. A model call made while `up` is
  away waits for it, up to two minutes. Before, every running turn ended with exit 143,
  `runner_stopped`.
  - When `up` comes back from another build, or with another option for its runner
    (`-replay=false`), the runner of the earlier build finishes its running
    turns, takes no new ones, and then leaves. `up` then starts a runner of its own build. Turns
    asked for in between wait in the queue until then.
  - The runner leaves on its own when no agent of its runs and `up` is gone, so a stopped `up`
    leaves no process behind. A turn's end it could not send is kept in `finishes/`, and the next
    runner sends it when `up` is started again.
  - The runner keeps its own record in `runner/events.db`, a copy of `up`'s the first time, and its
    log in `logs/runner.log` (its own output in `logs/runner.out`). It shares the rest of `up`'s
    data folder: the folders, the session copies and its identity.
  - Its agents call the runner's own gateway, which relays to `up`. `up`'s own address no longer
    serves model paths (404), and `POST /api/v0/turns` no longer returns `base_url` on `up`, as on
    `server`. A turn's stand-in sent on another turn's path is refused by the runner's gateway
    (403) and recorded nowhere, on every runner now, not only `up`'s.
  - Control names a runner's turn's folder in its record from the turn's workspace, and gives a
    runner the saved agents' names with each turn's start, so a session that changes agent still
    names the earlier ones.

### Fixed
- **Apply no longer writes over a file you edit while it runs.** It checked every file before it
  fetched and staged what it writes, then wrote without looking again, so an edit you saved in
  between was replaced. It now looks again at every file just before the first write, and refuses
  as the check would have, naming each file; nothing is written. A stop during that look writes
  nothing either. (#102; the fix is Kunal Roy Choudhury's, from #107.)
- **Apply leaves alone a file already as it would write it**, and does not list it as written.
- **When a turn ended, and how, is decided once, by control.** A turn's end is its job's end on
  control: a finish control took, or an attempt it found lost. `GET /api/v0/turns` reads the turn's
  state from there once its job has ended, and a run's `run.ended` says only how its agent ended.
  Before, a turn whose agent finished but whose changes control never got read `finished`, with
  no changes to apply. This follows Buildkite and Temporal: the server records a job's end once
  and refuses a second; the agent learns it from the server's answer.
- **A turn that ended while control was away stayed "running"**, and a control restart longer
  than the 30-second lease ended every running turn with `runner_lost`. Control renews every
  running lease when it starts. A runner keeps no clock of its own over a turn: it stops one only
  when control answers that the turn is no longer its own. So a turn goes on through a restart of
  `up` or `server` of any length, and through a dropped link shorter than the lease.
- **A turn control found lost while its runner could not reach it no longer shares its copy.**
  The next turn of that workspace waits until the runner has heard and stopped the lost one's
  agent. In a copy everything waits for everything earlier, a lost turn or command still
  stopping among them, with one exception: a turn runs beside a command (`run_command`).
  A command, a discard, an update, a close or a put-away waits for all of it.
- **A turn's end is never dropped before control answered it.** A runner keeps it in
  `finishes/` until control took it or answered that the turn is no longer current. The turn's
  record goes before its finish: a runner that leaves while control does not answer the record
  keeps the end for the next runner, which sends both. A record control answers with a server
  error three times is given up, as Buildkite gives up a job's failed log chunks: the finish goes,
  and control closes the run whose end it did not get.
- **A turn never ends finished unless control holds its changes.** A reply cut after its
  headers, or no answer, is tried again as the finish is. If control keeps refusing the changes,
  or the copy cannot be read, the turn ends failed (`changes_not_kept`) and says so.
- **A turn taken just before a restart ran 30 seconds late.** Control now queues such a turn
  again as soon as it starts, since nothing was spent on it, and a runner takes it at once.
- **A finished turn whose last record never reached control blocked its session**
  ([#98](https://github.com/staysup/agentbus/issues/98)). Control now closes the turn's open run
  with the attempt, and the turn reads as its job ended. A run ends once: the record keeps the
  first `run.ended` of a run. Thanks to ayush585 for the report and the two tests.
- **A turn whose agent could not start left its reason only in the runner's own record.** Its
  `run.ended` now reaches control's record, as a started turn's does.
- **A runner stopped while control did not answer a turn's start never stopped.** It tried the
  start again without pause. It now drops the start, which control queues again when it is back.
- **A turn could edit up's built-in runner's record.** `runner/events.db` and `runner/build` are
  now among the data folder's files no turn may edit.
- **A file moved over another of the same size and time is no longer lost**
  ([#89](https://github.com/staysup/agentbus/issues/89), [#97](https://github.com/staysup/agentbus/pull/97)).
  A checkpoint trusts a file's size, time and mode only when its ctime is also older than the last
  look. The system sets ctime on every write, rename, link and chmod, and nothing can set it back.
  Before, `mv new.go old.go` in an overlay copy kept `old.go`'s old content in the record, and Apply
  removed `new.go` and said applied. An edit that put the time back (`touch -r`, `cp -p`,
  `rsync -t`) was missed the same way. A Copy workspace records its checkpoints through git, whose
  stat cache compares ctime to the second, so such an edit made in the same second as the copy
  was missed there too. It now holds git's cache to the same rule, and hashes again any file whose
  ctime or time is within 2 seconds of the copy's last record. Thanks to `kunalgoesbyken` (#97).
- **Apply no longer writes over a file the person moved in**. The same rule now holds in your
  folder. Where a copy's Base recorded a file by size, time and mode only (an overlay copy), Apply
  took a file still showing them as untouched and wrote over it. So when you moved another file of
  the same size and time over it during the session, its content was lost. Apply now trusts that
  only when the file's ctime is older than when the copy began reading your folder. Otherwise it
  reads the file, and refuses the apply as changed when it cannot show the file is the Base's. The
  same holds when a copy reads a file's Base content from your folder. A changeset now records that
  time (`base_taken`); one made before 0.6.8 has none, so such a file refuses rather than being
  trusted.
- **Edits to committed build output reach Review and Apply**
  ([#87](https://github.com/staysup/agentbus/issues/87)). Before, an edit to a committed file
  under `dist/`, `build/`, `target/` or another built-in folder, or to a file added with
  `git add -f` past your `.gitignore`, never reached Review or Apply, and Apply said applied. A
  Copy workspace now asks git at every checkpoint, and on your side of every Update, which files
  are the work, of the repo each file is in: your folder's own, each nested repo and each
  submodule, each found the way git finds it. A file that repo tracks is always recorded, so one
  removed in a turn and made again in a later one is recorded again rather than applied as removed.
  What else is left out is that repo's own rules only: its `.gitignore` files, its
  `.git/info/exclude` and its `core.excludesFile` (a relative one read from its work tree, as git
  does), else yours. The built-in list (`node_modules/`, `dist/`, `build/`, `target/` and the rest)
  still applies at your folder's top, but git applies it, less any built-in folder git finds a
  tracked file in. So a new file beside a committed one reaches Apply in `dist/` and in `Dist/`
  alike, a `node_modules/` your repo does not ignore stays out, and a parent repo's rules no longer
  reach into a nested repo, as `git status` there does not read them. A folder that holds its own `.git` is that repo's
  to decide, even where a rule of the repo above leaves the folder out; a repo the agent makes in
  the copy is asked as it is now. Submodules opened as the
  folder, worktrees, split indexes and SHA-256 repos are read too; an index git cannot read fails
  the checkpoint instead of dropping its files. A tracked file is found under the name your folder
  lists it by, so a case rename of a force-added `config.local` to `Config.local` is a rename, and a
  name your disk keeps in another Unicode form than git's index is found too. Only another spelling
  of the same name stands in for it, never a hard link under another name. This holds for
  copies made from 0.6.8 on; start a new session for an older one.
- **A case-only rename reaches the folder on a disk that ignores case**
  ([#76](https://github.com/staysup/agentbus/issues/76)). On such a disk (macOS by default, ext4
  with casefold) a look-up of `button.tsx` finds `Button.tsx`, so a checkpoint took the old name
  as still there. Renaming `button.tsx` to `Button.tsx`, or `comp/` to `Comp/`, left Review empty,
  and Apply said applied with the folder unchanged. A name now counts only as its folder lists
  it. The rename shows in Review, applies, is put back by a Discard, and comes in with an Update
  when the person makes it. This holds for Copy workspaces made since 0.6.6.

## 0.6.7 (2026-11-27)

### Added
- **An agent hands a long command to AgentBus, and its turn ends.** On Claude Code 2.1.332 a
  background command keeps `claude -p` running until the command ends, so a 10 to 15 minute gate
  held the turn, and the person's messages waited behind it. Coordinators ran gates with `nohup`
  instead, which nothing recorded and nothing reported. Now an agent calls the `run_command` tool
  (or `POST /api/v0/commands`) and ends its turn. The command is a job: it runs in the turn's
  direct workspace (the folder itself), on the runner that holds it, under
  the turn's command rules, once the turn has ended. While it runs, a turn the person sends does
  not wait for it. When it ends, a new turn in the session carries the command, how it ended, its
  exit code and the end of its output (16 KiB). `command.ended` records it, its delivery is an on
  (`GET /api/v0/ons`, event `command.ended`), and `GET /api/v0/commands/{id}` and
  `POST /api/v0/commands/{id}/stop` read and stop it. A command the rules would hold for a person
  is refused, since no one is there to answer. It counts as work the turn asked for, under the
  limits. A command never gets more than the turn that asked for it may do: AgentBus has no wall
  of its own for a command yet, so it is refused, saying why, when the turn is limited in a way the
  command would escape (edits forbidden or read-only, or its harness's own sandbox: Claude Code in
  a sandbox copy, Codex always). The runner decides it once, at the turn's launch, from the limits
  the harness starts with (`harness.CommandLimit`), and records it on the turn's `turn.started`
  (`commands_run`, `command_limit`), which a runner sends to control before the turn's agent
  starts, so control never reads ahead of it; control refuses by that record, and a turn whose
  runner records no limit (an agentbus from before this) takes no command. A run control saw
  start always ends there: when a turn's attempt ends, control closes any run of it whose end the
  runner did not send (its agent failed to start, or the link lost the end), so the session's
  next turn starts.
- **AgentBus keeps each turn's history within a budget, by itself.** Own replay used to put the
  whole session in front of every turn, so a long session grew until its harness compacted. Now,
  at each turn's start, the history it builds fits a budget: 40% of the model's window by default,
  well below any harness's compaction point. Under the budget nothing changes. Over it, older turns
  are shortened in one step down to half the budget, oldest first: long tool results (over 2 KiB)
  become a stub that says what it was, how it began and the API call that fetches it back; then
  long tool-call inputs the same way; then the oldest turns become AgentBus's own summary (the
  person's words and the model's last words, each cut past 2,000 bytes, AgentBus's notes, a line
  per tool call). When the summary itself grows too big, a step leaves the oldest turns out of it
  for one line naming how many and their range, so a session of any length stays within the
  budget. The three newest turns go in whole while that is enough. When even that does not fit,
  the newest turn is shortened too: the budget wins, and every turn starts within it. Images are
  counted by their block (about 1,600 tokens each), never guessed from long text. Each step is frozen: the next turns carry its bytes unchanged, so the prompt cache
  keeps working, and a turn's log, once written, stays word for word until it is left out. No model
  is called for it. The record keeps every byte, and the turn's stored requests are what the model saw.
  `history.shortened` records each step. The budget is `budget` in
  `GET/PUT /api/v0/settings/compaction`; control sends it to every runner with its settings, so a
  runner on another machine keeps the same budget. Claude Code, Codex and OpenCode alike.
- **A workspace's last action.** `GET /api/v0/workspaces/{id}` (and the list) adds `last_action`:
  the newest outcome of an apply, discard, update or close, as the record holds it: a
  quick look at what happened last. `GET /api/v0/workspaces/{id}/outcome?event=` reads one
  action's outcome by the event its reply named (404 until it has run): the read a caller polls,
  since a later action replaces `last_action`.
- **`workspace.failed`.** A discard, update or close that ended without doing its work records it:
  the action, why, and who asked. The runner refused it, its runner stopped answering while it
  ran, or its runner was removed before it took it. Before, such a job recorded nothing, and only
  a caller still waiting on the route heard why. It takes the id the action's success event would
  have had, so one request has one outcome. A refused apply is still `workspace.applied` with
  result `refused`.

### Changed
- **Turns you send start at once.** A runner used to run 4 turns at once, whoever started them, so
  builders a coordinator started could fill every place and hold your own messages in the queue
  (10+ minutes on 2026-11-26). Now your turns have a lane of their own and are not counted. They
  wait only for a turn already running in their workspace (one copy runs one turn) and their
  session's earlier turns. Within a workspace your turn goes ahead of the turns agents asked for
  that have not started yet, such as `ask_agent` builders queued in the coordinator's workspace; no
  job passes a discard, update or close. The limit holds only for delegated work, the turns
  agents start (in any session, the person's own included: who asked decides it) and the replies
  delivered into sessions agents started. It is 8 by default, set by
  `[limits] max_delegated_at_once` in the settings (1 to 64), and a change holds for the next turn
  a runner takes, with no restart. `GET /api/v0/runners` says how it stands: `delegated` with
  `at_once`, `busy` and `waiting`, and each runner's own (its `waiting` counts the turns bound to
  it by its copy or its machine). Control counts the places; a runner runs
  every job it takes, and the engine no longer refuses a fifth turn with 429.
- **`agentbus up -max-runs` is retired.** It is ignored, with a note saying where the limit is now.
  `agentbus runner -capacity N` stays, as a machine's own ceiling on delegated turns; without it
  the settings decide.
- **Runner protocol 6.** A take names its lane (`folders`, `delegated` or `interactive`) in place
  of `folders`. A runner and control of different releases refuse each other with a plain message:
  upgrade both.
- **A harness that compacts inside a turn is let through.** Own replay used to refuse a main
  request the harness had compacted, which stopped the turn. Now, once a request of the turn has
  carried the history, a compacted one goes on as the harness sent it (Codex's under the session's
  thread id, as the turn's other requests). The gateway judges every main request once, by the
  layout test it forwards by, in every turn, and records the verdict on the call as
  `history.compacted`. That one test is the only place a compaction is decided: in a turn that
  carries a history the recorded verdict says, and in a turn with none own replay applies the same
  test to the stored request, which is the agent's own. Nothing depends on the harness's summary: the next turn is built from the
  record, from the turn's last request before the compaction, then a note that the turn went on,
  how many calls followed and the model's last words. A request not in the fresh layout before any
  request carried the history is still refused.
- **A Copy workspace puts itself away.** Once its work is all applied or discarded and the
  workspace has been quiet for 30 minutes, AgentBus removes the copy itself, as Close does.
  Sessions and the record stay, and the next turn makes a fresh copy. A copy with unapplied work
  is never touched. If anything happened in the workspace since (a turn, an apply, a discard, an
  update, a preview, a close), or work is waiting in it, the put-away does nothing. The record says
  which: `workspace.closed` with `put_away` (the on and event that queued it, when it was queued
  and when it came due), or `workspace.kept` with why. The quiet time is a setting,
  `[workspaces] put_away_after_minutes` (30 by default, 0 is off). Turning it off also stops a
  put-away already waiting. When several wait at once, the one for the latest event decides.
- **A job may wait until a time.** A job can carry a time before which no runner takes it
  (`not_before`). Until then it holds no place in its workspace's lane, so a turn sent meanwhile
  runs at once. The put-away is the first job that uses it.
- **An on may watch the record and queue a job.** Besides "a turn completed, deliver its reply",
  an on can now watch a kind of event on the record and queue a job in that event's workspace. It
  keeps a cursor in the record and fires once per event. The put-away is control's first built-in
  on, over `workspace.applied` and `workspace.discarded`. `POST /api/v0/ons` still registers only
  a turn's on.
- **List the ons.** `GET /api/v0/ons` lists the ons still waiting to react, oldest first: each
  one's id, the turn it watches, the session it delivers to and the turn that registered it.
  `session` keeps the ons that deliver to that session. The main token sees every on; a turn
  token sees the ons it may remove: those its own turn registered and those that deliver to a
  session it may read. Finding them used to take a read of `jobs.db`.
  The ons a turn's ask records with it (`delivery` on `POST /api/v0/turns`, as ask_agent does)
  are listed too. One that fired or was removed drops out.
- **Every answer of a turn.** `GET /api/v0/turns/{id}` adds `replies`: each answer the turn gave,
  oldest first, with its text and time. A turn can answer more than once, as when Claude Code
  resumes after its own background command ends; `reply` still holds the last. Before, the
  earlier answers showed only in the turn's events.
- **Apply, discard, update and close answer at once.** Each queues its job and answers 202 with
  state `queued` and `event`: the id the record gives its outcome. None waits up to 30 seconds for
  the job to run any more. Poll
  `GET /api/v0/workspaces/{id}/outcome?event=` with it until it answers 200: `workspace.applied` (result
  applied, refused with each file in `conflicts` and why, or failed), `workspace.discarded` (with
  `dropped_turns`), `workspace.updated` (updated, merged or conflict, with the files),
  `workspace.closed`, or `workspace.failed`. Asking for the same apply while it waits or runs
  makes no second one: it answers 202 with the same event. Nothing to do still answers 200 with
  `already` true, and a refusal before anything is queued (another action waiting, a closed
  copy, an offline machine) keeps its status. **Breaking:** a refused apply is no longer a 409
  with its files; the files are on the outcome. Discard's reply has no `dropped_turns` and
  Update's has no `updated`, `conflicts`, `unresolved` or `unmergeable`: those are on the outcome
  too. `GET /api/v0/turns/{id}/diff`'s `apply` names its outcome's `event`.
- **A Claude Code Copy session reaches GitHub and the package hosts, and writes your caches.**
  Copy limits where an agent writes, not what it reads. `gh` and GitHub, the npm, PyPI, Go, Yarn
  and crates.io hosts are on the sandbox's list, Go can check TLS, and your cache folders are
  writable as the README promised. The copy allows no local sockets (`allowAllUnixSockets` is
  false), so Docker, whose bind mounts would write outside the copy, does not work there: use a
  Direct session. Socket grants in your own managed, MDM or user Claude Code settings still apply
  in a Copy session; 0.6.8 closes that.
- **A malformed `session` query is 400 for every caller.** On `GET /api/v0/events` and
  `GET /api/v0/turns`, a `session` sent twice, empty or not shaped as a session id is refused
  with 400, the owner's token included. A turn token sending it twice got 403 before.

### Fixed
- **A file changed since the last checkpoint is read again, even with its old size and time**
  ([#89](https://github.com/staysup/agentbus/issues/89)). A rename over a file of the same size
  and time, or `touch -r`, made a checkpoint think it unchanged, and Apply said applied without it.
  A file now also needs a ctime older than the last look. Thanks to Kunal Roy Choudhury
  (`kunalgoesbyken`, #97).
- **A session whose newest turn's history cannot be rebuilt goes on by transcript**
  ([#100](https://github.com/staysup/agentbus/issues/100)). If `up` and its runner both died
  mid-turn, every later turn of the session was refused with 409. Thanks to Kunal Roy Choudhury
  (`kunalgoesbyken`, #101).
- A test now proves Apply refuses a truncated changeset and writes nothing. Thanks to Rodrigo
  Boratto (`rwrz`, #109).
- **The owner's `GET /api/v0/events?session=` opened a stream of no session** instead of
  refusing. The door checked the query only for a token that does not reach everywhere.
- **A reply the main token delivered into a session another tree had continued joined that
  tree.** A session's tree is now its first turn's: a session the person started has none, even
  after another tree's turn delivered into it.
- **A compaction from before 0.6.7 no longer leaks the harness's summary into the next turn.** In a
  turn with no earlier history, whose stored requests are the agent's own, own replay now applies
  the gateway's own layout test to the stored request. So a record written before
  `history.compacted` existed, or a call the gateway could not judge after a restart, is rebuilt
  from before the compaction. Before, such a session failed to continue (before 0.6.7) or carried
  the summary (0.6.7).
- A history step that changed nothing is no longer recorded as `history.shortened`; the
  compaction note says "1 more model call".
- **A retry of a turn that had ended answered `running`.** `POST /api/v0/turns` sent again with the
  key of a turn that already ended now answers how it ended (`finished`, `failed` or `stopped`), as
  `GET /api/v0/turns/{id}` does, with no `base_url`.
- **An on over a turn with no job answered "no such turn".** `POST /api/v0/ons` for a turn you may
  read but that no job of this service ran (an older turn, or one recorded at the gateway) now
  answers 409 and says why: nothing reports that turn's end, so no on could react to it. A turn you
  may not read still gets what any such turn gets.
- **An OpenRouter call on your own provider key (BYOK) was recorded as $0 and complete**
  ([#94](https://github.com/staysup/agentbus/issues/94)). On a BYOK call OpenRouter's `usage.cost`
  holds only its own fee, often 0, and the provider's charge is in
  `cost_details.upstream_inference_cost`. The call's cost is now both, in all three formats (Chat
  Completions, Responses and Anthropic Messages). A BYOK reply without the provider's charge
  records the fee as an incomplete cost, with `usage.cost_partial`, so a tree's cost limit no longer
  reads the call as free and complete. `is_byok` is no longer reported as an unexpected field.
- **A close that failed part way could make an Apply delete your files**
  ([#96](https://github.com/staysup/agentbus/issues/96)). When Close could not remove one file of a
  Copy workspace's copy (a file you locked in Finder was enough, since the copy keeps the lock), it
  had already removed the others. The workspace stayed open, the next turn ran in what was left, its
  changes listed your files as deleted, and Apply deleted them. Since a settled copy now puts
  itself away, this could happen with no one pressing Close. Now a copy exists only while its
  record does: the record is written last when a copy is made and taken away first when one is
  removed, so a turn never runs in a half-made or half-removed copy, and nothing is applied from
  one. Close clears locks and closed modes on the copy's own files and links (never on yours), so a
  command in the copy cannot make it unremovable. A close that cannot move the copy out of its place puts the
  record back: the copy stays whole, the workspace stays open (no `workspace.closed`), and a close
  sent again tries again. What a close moved aside but could not remove is removed when the runner
  starts again, and a copy a stopped Open left with no record is removed by the next close. This
  holds for the copy, overlay and git backends: a git worktree is moved aside the same way, then git
  forgets it, and one a stopped `git worktree add` left locked is unlocked and removed by the next
  turn or close.
- **A stop now stops a copy that is being made** ([#95](https://github.com/staysup/agentbus/issues/95)).
  While a Copy workspace's first turn made its copy, a stop of the turn answered 202 but the turn
  kept running, and Ctrl-C to `agentbus up` (or a stopping `agentbus runner`) did not exit until the
  copy was done. Now every step of making a copy stops: the copy within one file or one 32 MiB
  piece of a big file, the hashes of its first checkpoint within one 32 MiB piece, a git worktree's
  `git worktree add` and its carried edits, and an overlay's snapshot. A copy whose stop came at any
  step, its last included, never writes its record, so its turn never starts. A stop fails a
  checkpoint; it never leaves a file out as if it could not be read. A stopped turn reads
  stopped; a runner that stops fails the turn with `runner_stopped`. A copy made in one clonefile
  call on macOS is still quick and is not stopped part way.

## 0.6.6 (2026-11-26)

### Added
- **Close a workspace.** `POST /api/v0/workspaces/{id}/close` ends a Copy workspace's copy for good:
  the copy, its checkpoints and its applied state. Sessions and the record stay, and a session's
  next turn gets a fresh copy. A close waits behind any turn, apply, discard or update in that
  workspace. The cockpit lists each machine's open workspaces on its runner page, with Close.
- **The owner on the record.** Every stored event carries the owner's id (`owner`, one per data
  folder) beside the agent that acted. Events are history: changing access never rewrites them.
- **One rule set per turn.** A turn runs under the rules saved when it starts: its commands, its
  tools and its API calls alike, and `turn.started` records which (`rules_version`). An edit to
  the rules applies from the next turn. A start sent again, the copy's preparation and a reopened
  store all keep the turn's saved rules.
- **OpenCode on xAI**, with the xAI API key set in Settings.
- **A session in several folders.** `POST /api/v0/workspaces` takes `folders` (2 to 8, on one
  machine, Copy only). The copy holds each folder side by side under its name, and the agent works
  at its top. Review lists every folder's files under its name. Apply checks every folder before it
  writes any, and a conflict in one refuses the whole apply. Discard and Update cover every folder.
  A file the agent leaves beside the folders, in none of them, refuses the apply until it is moved
  or discarded.

### Changed
- **A turn is queued first.** `POST /api/v0/turns` answers at once, and the `wait` parameter is
  gone: it held the reply up to 30 seconds and refused an agent's token without `wait=false`. A
  turn that cannot start, such as one whose program is missing on the runner, is recorded as
  failed with its reason.
- **One auth check.** Every route asks the caller's grant one question, whether an action may
  happen in a place, and the grant answers. Who asked whom is stored once.
- **An agent reads the sessions of the workspaces in its reach**, by one rule, and may watch any
  turn it may read. A watch an agent registers counts under the job limits.
- **An approval answered already replies 409**, as one still being answered does. 404 means no
  approval by that id.
- **An agent may do what you may, narrowed by three things only.** Where it works (a Copy session
  reaches its own workspace and the copies its session made; a Direct session reaches its machine),
  your brakes (Agents may apply, the command and tool rules, the limits on depth, jobs and cost),
  and it never changes its own brakes (settings, saved agents, tools, runners, keys, subscriptions,
  approvals). So an agent may now discard, update or close a copy it made, list the sessions,
  workspaces and approvals it may read, continue or stop a session in its reach, archive one, and
  have a reply delivered to any session in its reach. A Direct agent may make a Direct workspace on
  its machine. A program event an agent writes names it as the origin.

### Removed
- **The file routes and folder grants.** `POST /api/v0/files/read`, `/list` and `/write` are gone,
  with the folder grants they used and the "always for this folder" answer that made one. Their
  tools were hidden on 2026-11-23 and nothing called the routes. An agent reaches files through its
  CLI's own tools. A record made before keeps its old grants table; nothing reads it.

### Fixed
- **A delivered reply escaped its request tree's limits.** A turn could make an empty session and
  have a reply delivered there. The delivered turn started a new tree at depth zero, with fresh
  depth, job and cost limits. A reply a turn asks for now stays in that turn's tree, whatever
  session it lands in.
- **The limits on asked work are counted by turn, in one place.** Every turn now records the
  request tree it belongs to when it is made, and the depth, job and cost limits are checked where
  any turn is made: asked work, a reply delivered to the asker, a reply an on delivers. Two gaps
  this closes: a turn watching itself kept getting new turns past the cost limit, and continuing
  another session counted that session's whole earlier cost against the asker's tree. Cost is
  now the tree's own turns only.
- **An empty `?session=` on the event stream is refused.** It was read as naming no place, so an
  agent's token got every session's events, other copies' diffs among them. Every route now
  refuses a missing or empty place, for every token.
- **Edits inside a repo nested in the folder were lost.** A committed repo inside a session's folder
  was recorded as a commit pointer only, so the agent's edits inside it never reached Review or
  Apply, and nothing said so. A new session's copy now records a nested repo's files as its own,
  found again at every checkpoint, so they are in Review, Apply, Discard and Update like any other.
  A repo the folder's `.gitignore` ignores stays out, as before. Sessions started earlier keep
  their old behaviour.
- The gateway decides a codex `exec` command known only at run time as `$cmd`. Thanks to Kofi
  Akpor (`akpor-kofi`, #80).

## 0.6.5 (2026-11-24)

### Added
- **Update from my folder.** When a Copy session's copy has fallen behind your folder (another session applied,
  or you edited), Update brings your folder into the copy by a three-way merge, so the session's work sits on top
  and the next Apply writes only that work. It never touches your folder.
- **Merge.** When Update finds files changed on both sides, Merge puts both sides into those files in the copy and
  asks the agent, in one goal sentence, to combine them. Apply refuses a file that still holds conflict markers.
- **Review the whole workspace.** `review_turn` with no turn reviews everything not yet applied, across turns.
  The turn instructions now point agents at the full API description.
- OpenCode sessions continue from AgentBus's own record, like Claude Code and Codex. Thanks to Alfred
  (`alfred-pithu`, #73).
- Codex cache-write tokens are read into usage and cost. Folder registration is recorded as `folder.registered`
  (the reference and the machine, never the path).
- A folder typed as `~` or `~/...` is the runner's home. Thanks to Suraj (`Suraj-Upadhyay`, #84).
- Codex's web search is recorded as a service call. Thanks to `akpor-kofi` (#78).

### Changed
- **Rules allow everything by default except subagents.** The default Allow list is now `*` (every command) and
  `tool:*` (every tool), Ask is empty, and Forbid holds `tool:subagent`. Forbid wins over Ask, Ask over Allow. A
  command or tool on none of the lists is held for a person. The redundant `tool:edit` default is gone.
- **The `unlisted` setting is retired.** An older `permissions.toml` or stored policy that still sets it keeps
  working, with the key left out.
- **Direct keeps no record of file changes.** A Direct session works in your folder as it is; AgentBus no longer
  hashes the folder at each turn. Its Changes tab says so.
- The folder tools `read_file`, `list_folder` and `write_file` are hidden from agents, Settings and the turn
  view. The HTTP routes stay for a later release.
- When a runner stops answering mid-turn, the turn ends with "The runner stopped answering; send the turn again."
- `-listen` on a busy port says to stop the other process or pick another port. Thanks to Alfred (#69).
- A source build without a packed cockpit says how to get one. Thanks to Alfred (#67).

### Breaking
- The events `session.opened` and `session.closed` are renamed `run.started` and `run.ended`: they mark one
  run of an agent, not the session. `session.registered` is retired. Old stores are read as before.
- The runners API no longer reports `sandbox`. It described the whole-agent wall retired in 0.6.4 and decided
  nothing; that wall's code is removed. A runner of an older build may still send the field; control ignores it.

### Fixed
- **Apply lost files on a case-only rename or through a link** (#65). An apply now looks each path up as the
  checkpoint lists it. Thanks to `atropos0902` for the report and the fix (#72).
- The gateway suggests no allow rule for a line the shell cannot parse. Thanks to `akpor-kofi` (#79).
- `tools/bench` applies through `POST /api/v0/workspaces/{id}/apply`.
- A test helper that read a queued run reply as finished made the integration tests fail under load.

## 0.6.4 (2026-11-23)

### Added
- **Use any model.** Claude Code can run on any model OpenRouter offers; the agent stays Claude
  Code, the model behind it changes.
- **OpenCode** joins as a harness, on an OpenRouter key.
- AgentBus records OpenRouter's Chat Completions format, with its cost.
- **Direct, Copy or Locked, per session.** Copy (the default) works in its own copy of your folder:
  commands write only inside the copy, reads stay open, the network and local services work as
  normal. Direct works in your folder itself. Locked comes later.
- **Workspaces, Review, Discard.** A Copy session's workspace holds its copy; read the changes, ask
  another model to check them with Review, then Apply or Discard.
- **One sign-in path (Connect) in every mode.** On `agentbus up` a turn runs in your real home, so
  your setup (`CLAUDE.md`, hooks, plugins, skills, `gh`, `aws`, `ssh`, `gitconfig`) comes along.
- A turn's record comes back in one read.

### Changed (breaking)
- Apply and preview act on a workspace: `POST /api/v0/workspaces/{id}/apply` replaces
  `POST /api/v0/turns/{id}/apply`, and `GET /api/v0/workspaces/{id}/changes` replaces
  `GET /api/v0/sessions/{id}/changes`.
- New routes: `POST /api/v0/sessions`, `POST /api/v0/workspaces`, `GET /api/v0/workspaces`,
  `GET /api/v0/workspaces/{id}`, `POST /api/v0/workspaces/{id}/discard`.
- The `[sandbox]` mode and `[network]` contain/allow settings are retired with the whole-process
  wall. An older `permissions.toml` or stored policy keeps working with those keys left out. The
  `isolation` and `home_files` settings stay.
- At startup, sessions are migrated to workspaces, idempotently and without deleting or moving
  anything on disk. Back up your data folder first.

### Fixed
- The file tools (`read_file`, `list_folder`, `write_file`) for a session whose folder is on another
  machine no longer act on control's own disk; they are refused with a 409. Thanks to Ahmed
  (`ahmed-elnashar`) for the fix (#56).
- `agentbus up` says which data folder it uses, and whether it is new.
- The install script prints the exact PATH line for your shell, with a literal `~`.
- Plainer words for two known failures (an agy sign-in that needs a retry, a sandbox the machine
  cannot build).
- Ask-flow cleanups.

### Cockpit
- A Direct / Copy / Locked selector in New Session (Locked disabled, "coming later").
- Review beside Apply in the changes panel; workspace status; Discard on a Copy session.
- Settings drops the Isolation group; it is now Subscriptions, Commands, Limits and Config.

## 0.6.3 (2026-11-20)

### Added
- **Archive replaces close.** Archiving hides a session from the list without deleting anything; it
  can be unarchived, and works even while a turn runs. Closing no longer deletes a session's copy.
- The record works as an event log that readers follow from where they left off; an event a reader
  keeps failing on is set aside rather than blocking the rest.

### Cockpit
- Archive and Unarchive replace Close; the list hides archived sessions, and Show archived brings
  them back.
</content>

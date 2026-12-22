# Security

Thank you for helping keep AgentBus safe.

## Report a vulnerability privately

Email **security@staysup.io**. Do not open a public issue for a security problem.

Please include:

- What the problem is, and what an attacker could do with it.
- The steps to reproduce it, with the smallest example you can.
- The version (`agentbus version`) and the operating system.
- Any logs or output that show it, with secrets removed.

We reply in writing. We will confirm we received your report, tell you what we find, and let you
know when a fix is out.

## What is a security boundary

The boundary is the **wall** and **Apply**. In Copy and Sandbox the whole agent runs inside one
srt wall. Copy: the agent can only change its own copy; your code changes only through Apply. The wall is early work and
we are still hardening it.

The permission rules (Allow, Ask and Forbid) are **a guard against mistakes, not a security
boundary.** They read the command the agent writes. A program that runs other code can get past
them: an interpreter with inline code, a shell that reads a pipe or a file, or an option whose
value names a command. Claude Code's own docs say the same of its Bash rules
([Permissions](https://code.claude.com/docs/en/permissions), "What a Bash rule doesn't match"):

> A Bash rule matches the command text Claude writes, after Claude Code splits compound commands
> and strips wrappers. It doesn't match the same program invoked in a different form, so a deny or
> ask rule covers the invocation Claude usually produces and isn't a security boundary around the
> program.

> For filesystem and network enforcement that doesn't depend on the command text, use sandboxing.

## In scope

- **Getting past the wall.** Writing anywhere but the agent's own copy, temp folder, caches and
  each agent's own state, or reading AgentBus's data folder (its token, keys and record). A read
  or write made through Docker is not: see below.
- **A change that reaches your folder without Apply.** The agent's writes in Copy and Sandbox
  must reach your folder only through review and Apply.
- **API keys.** The keys that guard the API, and anything that lets a caller skip one, use a
  revoked one, or read a key's value back from AgentBus.
- **The gateway.** It sits between the agents and the model vendors and carries your sign-in.
  This includes a request it forwards without applying the turn's rules.
- **Approvals that grant more than you approved.** For example, an "always" on one call that
  allows other calls too.
- **Secrets that reach the record.** How AgentBus stores API keys, and keeps keys and the
  agents' own logins out of events, logs and files, by the rules in
  [How keys are hidden in the record](#how-keys-are-hidden-in-the-record).

A Codex Sandbox turn whose rules forbid edits is refused at its start. The own subagents of
Claude Code, Codex and OpenCode are off in every mode. Antigravity cannot turn its own off, and
each of its turns says so.

## API keys

Every API key has a name and a policy. A key is made with its maker's policy or a narrower one,
and in this release every key is Direct: your authority. Each key records who made it: another
key, or a Direct agent's turn, which acts as you. The first key is only the first. A key made
before 0.6.16 is yours, made by no one, and stays Direct. AgentBus shows a key once and keeps only its hash. `GET /api/v0/keys` lists names,
never a value. Every call a key makes is recorded under its name. Agents never get a key: each
turn acts with its own job key.

Any key can be revoked with `DELETE /api/v0/keys/{id}`, the first and the last too. So a leaked
key can always be shut off. A revoke stops the key's whole tree: every key made below it, by it,
by a Direct turn it started, or by a key such a turn made, and the cockpit sign-ins made from its
codes; and the running turns those keys started, with every turn those turns asked. Those turns
lose their reach the moment the revoke is recorded, before their runner has stopped them: control
refuses their tokens on its API and their stand-ins at its relay, so it adds no stored key to any
call of theirs it gets after that. A call it had already passed on still gets its reply. What stays:
the machines it approved, the triggers it registered, and what its turns already did. After a
leak, look for what the key did: the record names it on the turns it started and the keys it
made, and the service log names it on every call it made.

**The way back in is `agentbus open` on the machine.** It prints a one-time sign-in link for the
cockpit, and it needs no key. It works with every key revoked. `open` asks the running service
through a socket in the data folder (`ab.sock`). The folder and the socket belong to your OS user
and are closed to everyone else, and on macOS and Linux the service also checks that the process
connecting is your user. The call must also carry a proof: a random value `up` writes at each start
to `open_proof` (0600) in the data folder, which `open` reads. The socket does one thing: it makes
a one-time sign-in link. Each sign-in gives the cockpit a key of its own, named after the browser
and the day, such as `cockpit, Chrome, Dec 9`. It is in your list of keys and can be revoked like
any other. Past ten of them, the one used longest ago is revoked.

**A limit.** A Direct agent runs as your OS user, so it could use the socket too: Direct is you.
A Direct agent holds your authority on the API too: it can change your rules, your saved agents
and your keys, and answer its own approvals. Choose Direct only for an agent you trust as you.
Copy and Sandbox agents act only on their own work, and make no keys.
This is a guard, not a boundary. Copy and Sandbox agents also run as your OS user, and on macOS
their wall cannot shut one socket path, so they can connect to `ab.sock`. They cannot read the data
folder, so they never have the proof and get no link. `agentbus open` refuses to run inside a turn. Windows has no socket yet: use the link `up` prints.

**Where the first key is shown.** The first `agentbus up` prints it once on the terminal. It never
goes to the service log. It is also in the data folder's `token` file (mode 0600) until you
remove it. On the upgrade from an install before 0.6.15, your old token becomes your first key,
and stays in that file.

Where you keep a key is yours to choose: a password manager, the Keychain, an environment
variable, or a file only you can read. AgentBus never reads it from there. To move the first key
out of the `token` file:

1. Copy the file's one line into the place you keep secrets, such as
   `security add-generic-password -s agentbus -a "$USER" -w` on macOS, which asks for it.
2. Check it works: `curl -H "Authorization: Bearer $KEY" http://127.0.0.1:8787/api/v0/sessions`.
3. Remove the file: `rm ~/.local/share/agentbus/token`. AgentBus keeps working; it never
   writes the file again.


## Secrets on control

Control keeps secrets you set with `PUT /api/v0/secrets/{kind}/{name}`, such
as `model/anthropic`. **They are plain text files, not encrypted.** Each is one
file in the `secrets` folder of control's data folder. The file is readable by
your OS user only (0600), and the folder is closed to everyone else (0700).
Anyone who can read your files as you, or read a backup of them, can read the
secrets. Copy and Sandbox turns cannot read the data folder. A Direct turn runs
as you and can.

A secret can be set and removed, never read back. No route, reply, event or
log line holds its value. `GET /api/v0/secrets` lists names, versions, when
and by whom. Each set and remove is recorded as `secret.set` or
`secret.removed`, with the name and who, before the call answers.
Encryption at rest may come later, as another store behind the same API.

A remove that did not finish keeps the old file as
`.removing-<kind>.<name>.<tag>` in the secrets folder. That happens when a
remove stops before it is recorded, when it stops after its record but before
its cleanup, or when its cleanup fails. Each start logs the secret's name,
never its value. `GET /api/v0/secrets` shows what is set. To clear the file on
purpose, delete it. To put the secret back, rename the file to
`<kind>.<name>.json`.

Model keys are secrets too: `model/anthropic`, `model/openai`,
`model/gemini`, `model/openrouter` and `model/xai`. Control's relay sends an
agent's model call with its key on it, and only to that key's vendor. The
agent holds a placeholder, never the key. Control reads no key from its own
environment.

Before 0.7.2, model keys were kept as `<name>.key.json` in the
`subscriptions` folder. AgentBus no longer reads those files and does not
remove them. They hold a key in plain text: remove them once the new keys
work.


## Out of scope, and welcome as public issues and PRs

- **Getting a command past Forbid or Ask** by wrapping it or writing it another way. The rules
  are a guard against mistakes. Open a public issue or a PR to harden them.

## By design, not a vulnerability

- **Direct** has no wall and no rules. It works like your terminal.
- **Copy** can read your secrets, use the network, Docker and ssh-agent, and reach services on
  your machine. It has no permission rules. Copy's promise is about writes: the agent can only
  change its own copy; your code changes only through Apply.
- **Sandbox** has the same wall as Copy, so it can do the same things, except what your rules
  refuse or hold. The rules are a guard, not a boundary (above).
- **Docker in Copy and Sandbox can write your folder.** A turn can ask Docker to mount your project
  folder into a container and write to it there, without review or Apply, or mount AgentBus's data
  folder and read it. Docker is open in both by design.
- **Keys are hidden only in vendor and tool text in the record**, by the rules in
  [How keys are hidden in the record](#how-keys-are-hidden-in-the-record). Copies outside the
  record are not changed:
  - **Your files.** A key a turn writes into a file stays there, and Apply brings it back.
  - **Prompts.** A prompt or command keeps a key you typed into it, in the job queue too.
  - **Calls between a runner and control** carry the request as the agent sent it.
  - **A runner's pending results**, kept on its disk while control is away, are not redacted.
- **A token of AgentBus never goes to a vendor as a credential**, and nothing more. A credential
  is the value of a header or query parameter named as in [How keys are hidden in the
  record](#how-keys-are-hidden-in-the-record), in any scheme or list, read as written,
  percent-decoded up to 8 times (a header too), and with each run of standard base64 in it decoded
  (a token there counts as a whole `user:password` field). A query escaped more deeply is refused.
  A query in the vendor address you set (`ANTHROPIC_BASE_URL` and the like) is read too, but a
  token in it escaped more deeply is not hidden in the record. A token is one AgentBus makes with
  a prefix (`abe_` `abp_` `abq_` `abr_` `abs_` `abt_`); a key that was an older install's main
  token has none, so it is not seen if it is set as a vendor key. A call that carries a token there is refused before it leaves, and so is
  a call on your tool's own login or through control's relay that needs a credential and carries
  none. A call to a vendor carries no trailers. The check is of the call AgentBus sends: a proxy
  credential your environment sets (`HTTPS_PROXY` with a password) is added after it, and is not
  read. AgentBus does not read other headers, header names, the path or the body for tokens: a
  token the agent writes into its conversation goes to the vendor, and is hidden in the record
  only when it is written as in a credential AgentBus read.
- **A key only a runner's environment holds** is hidden in what that runner records and sends.
  Control never learns it, so a relayed call or the turn's own calls to the API can bring it into
  control's record.
- The known limits listed in the [README](README.md#known-limits), and the limits of the wall
  below.

## How keys are hidden in the record

The record is the events and the kept request and reply bodies. The code is
[`redact/redact.go`](redact/redact.go), with its known values in `redact/known.go` and the
places that remember them named below.

**Keys AgentBus remembers.** Each process remembers the keys it handles, in memory only, and hides
each one wherever it appears in what that process records:

- **In the gateway:** the value of the `Authorization`, `X-Api-Key` and `X-Goog-Api-Key` headers,
  and of any header or query parameter whose name's last word (split at `-` and `_`) is `key`,
  `apikey`, `token`, `secret`, `password`, `passwd`, `passphrase`, `authorization`, `credential`,
  `cookie` or `signature`. After `Bearer` or `Basic`, the value after it. Each value in a `Cookie`,
  without its quotes. Both what the agent sent and the credential control puts in its place, before
  any of the call is kept.
- **In a turn's or a command's environment:** the value of each variable whose name ends in one of
  those words, as above.
- **Tokens AgentBus makes or accepts:** each API key it makes, and the first key when a start
  reads it from the token file; its enroll token; each
  sign-in's token; and each turn's token and stand-in and every runner token, both when
  control makes one and when it accepts one, so a token made before a restart is learned at its
  next use.
- **Keys it stores:** every key the credentials store reads or writes.

A value is not remembered when it is under 16 characters or over 8 KiB, has a space, is only
digits, or is only small letters and `.` `_` `:` `/` `-`. Past 1 MB of values, the oldest are
forgotten. AgentBus's own tokens, runner tokens and stored keys are kept until the process
stops. One exception: a sign-in's token is kept that long only once the sign-in is approved. Anyone
can start a sign-in, so before approval its token can be forgotten like any other value.

A remembered key is found where it is written as it is, or inside a JSON string after JSON's own
escapes (such as `\u0046` for `F`) are read. It is not found in any other encoding: base64, URL
escapes, or JSON written as text inside another JSON string.

**Keys found by their look, in error text only.** The error text is an event's `error`,
`error_tail`, `stop_reason` and `recovered_reason`, and the `error` and `why` fields nested in it.
There, also hidden:

- **A known prefix:** `sk-ant-`, `sk-or-`, `sk-` (16 or more characters after it), `AIza`, `xai-`,
  GitHub's `ghp_` `gho_` `ghs_` `ghu_` `ghr_` and `github_pat_`, AWS's `AKIA` and `ASIA`, a JWT, and
  AgentBus's `abe_` `abq_` `abr_` `abs_` `abt_` `abm_`, GitLab's `glpat-` `gldt-` `glrt-` `glptt-`,
  Hugging Face's `hf_`, npm's `npm_`, Slack's `xox?-`, Stripe's `sk_live_` `sk_test_` `rk_live_`
  `rk_test_`, PyPI's `pypi-`, Docker Hub's `dckr_pat_`, DigitalOcean's `dop_v1_` `doo_v1_`
  `dor_v1_`, SendGrid's `SG.<22 chars>.<43 chars>`, Telegram bot tokens
  (`<8-16 digits>:AA<33 chars>`), and a PEM private key from its `BEGIN` line
  through its `END` line.
- **A value after a label** and `:` or `=`: `api_key`, `access_key`, `secret_key` and `private_key`
  (with `_`, `-` or nothing between the words), `secret`, `password`, `passphrase`, `cookie` and
  `credential` (each also plural), and `token`, `passwd` and `authorization`. The label may be
  quoted, and any name of two or more words joined by `-` whose last word is `key`, `token`,
  `secret`, `password`, `passwd`, `passphrase`, `authorization`, `credential`, `cookie` or
  `signature` counts too. Everything after it to the end of the text is hidden, whatever its shape.
- **A value after a flag:** `--api-key`, `--access-key`, `--secret`, `--secret-key`,
  `--private-key`, `--token`, `--password`, `--passwd`, `--passphrase`, `--credential`, with one
  dash or two (and any prefix joined by `-` or `_`, such as `--github-token` or `--db-password`). As
  after a label, the rest of the text is hidden.
- **The word after `Bearer` or `Basic`**, quoted or not, unless it is an ordinary word under 16
  letters.
- **The password in a URL**, as in `scheme://user:password@host`: from the first `:` after the
  user to the last `@` before the host, as Go's `url.Parse` splits it.

Anything else is left as it is, so ids, hashes, commit ids, blockchain addresses and transaction
signatures pass unchanged, in error text too.

## Limits of the wall

These are the deeper cases of the Copy and Sandbox wall. Each is known, and none is a
vulnerability. Sandbox's wall is the same as Copy's throughout.

### What a turn can read and reach

- **Copy does not hide your secrets.** Reads across your disk stay open, so `~/.aws`, `~/.ssh` and
  git credentials work as in your terminal, and a `.env` in a folder you read is visible. Only
  AgentBus's data folder is hidden. Docker runs outside the wall, so a container can read it, as
  it can write your folder. Sandbox reads what Copy reads.
- **Copy reaches services on your machine.** Loopback is open, so a program already running
  outside the wall (Docker, an OpenCode or other agent service) does what a turn asks of it. An
  OpenCode turn runs its own server inside the wall and never attaches to one already running.
- **MCP servers in your config load on every turn**, reviews included. On a Mac, a server that
  signs in with OAuth keeps its token in the Keychain, and macOS asks to let the session read it;
  deny it to keep that server off. What a server does is outside AgentBus's record.
- AgentBus has no file tools of its own: an agent reaches files through its CLI's built-in tools,
  which in a Copy or Sandbox session run inside the wall.

### What a turn can write

- **Copy writes only what is its own.** The agent writes its copy, its own temp folder
  (`$TMPDIR`), the session's package and build caches, and each agent's own state (its sessions and
  logs, never its settings). Everything else is refused: your code wherever it is, your home's
  config, the shared `/tmp`, and folders on your PATH. srt also keeps `.git/hooks`, `.git/config`
  and shell rc files in the copy from being written. Closing the session removes its temp folder
  and caches. A command an agent hands to AgentBus (`run_command`) runs in a copy made from the
  session's, inside the same kind of wall.
- **A refused write is recorded on a Mac, as best effort.** Each one is a `wall.refused` event of
  its turn, up to 20 per turn. Names that differ only in a random part (`xcrun_db-XXXXXX`) are one
  event with a count. A write refused on purpose (the list below, kept in each agent's registry
  entry) is marked `expected`, one event per listed path, and does not count toward the 20. The
  list only labels the record: the wall does not read it. srt reads refusals from macOS's log and
  can miss one when two arrive together. On Linux none is recorded yet.
- On Linux, a refused write in Copy is not recorded while Copy's Unix sockets are open; the write
  is still refused.
- **Some writes the agents try in Copy are refused on purpose.** Each agent still works without
  them, measured with Claude Code 2.1.333 and Codex 0.164.0:
  - Claude's plugins (`~/.claude/plugins`): plugins load in your terminal, not from a turn.
  - Claude's MCP discovery cache (`~/.claude/state`): it is found again on each turn.
  - Shell snapshots (`~/.claude/shell-snapshots`, `~/.codex/shell_snapshots`): later shells
    source them, so they are code that runs outside the wall.
  - Codex's `~/.codex/tmp`: the command aliases it puts on PATH.
  - Codex's session files and thread queue (`~/.codex/sessions`, `~/.codex/queue_*.sqlite`):
    Codex outside the wall resumes from them and starts queued turns from them, so a turn could
    give it instructions.
  - Codex's memories, goals and state databases (`~/.codex/memories_*.sqlite`,
    `~/.codex/goals_*.sqlite`, `~/.codex/state_*.sqlite`): Codex outside the wall trusts them. It
    puts memories and goals in its prompts, and the state database picks what a resume reads.
  - Claude's transcripts (`~/.claude/projects`): `claude --resume` outside the wall trusts them.
    Copy turns continue by AgentBus's own replay, so they do not appear in your own
    `claude --resume`.
  - Claude's socket in the shared `/tmp` (`/tmp/cc-socks-<uid>`): it links Claude processes to
    each other, so a walled turn does not open one to processes outside its wall.
  - Claude's cache (`~/.claude/cache`): `org-memory-discovery.json` there helps Claude outside the
    wall choose which memory to load.
  - Your own OpenCode folders (`~/.local/share/opencode`, `~/.local/state/opencode`): your
    OpenCode outside the wall trusts the database and permission rules there.
- **OpenCode keeps its state in a folder of the session's own in Copy and Sandbox.** AgentBus
  points `XDG_DATA_HOME` and `XDG_STATE_HOME` there, so its sessions, permission rules and locks
  never touch your `~/.local/share/opencode`. Every command the agent runs inherits the two
  variables, so other tools that read them keep their data in that folder too. Closing the
  workspace removes it. Checked live on 2026-12-08 (0.6.14): OpenCode works in Direct, Copy and
  Sandbox, and no AgentBus variable reached it.
- **A relative path in your global Cargo config does not resolve in Copy or Sandbox.** Cargo reads
  that config through a link in the session's cache, so a path such as `directory = "vendor"`
  resolves there. Use an absolute path.
- **Antigravity runs in a home of the session's own in Copy and Sandbox.** It reaches its login
  where it keeps it, as in Direct. On a Mac that home links your `Library/Keychains` folder, so
  Antigravity finds its Keychain item; on Linux it links Antigravity's login file. The wall refuses
  a file write through either link. When the Keychain has no Antigravity login, the turn ends at
  its start with a sentence that says how to log in. AgentBus checks only that the item exists.
- **On Linux, a state file an agent makes for the first time is refused.** The wall there allows
  the files that are there when the turn starts.
- **Docker in Copy and Sandbox can write your folder.** Docker and ssh-agent are open in Copy by
  design. A turn can ask Docker to mount your project folder into a container and write to it
  there. That change reaches your folder without Review or Apply. In Sandbox, a Forbid rule on
  `docker` refuses the plain command, but it is a guard, not a wall: use a Direct session for
  Docker work you watch yourself. On Linux with bubblewrap older than 0.8, the runner closes
  Docker in Copy (the next entry).
- **On Linux with bubblewrap older than 0.8, Docker and ssh-agent are closed in Copy.** On Linux the
  wall is bubblewrap's user namespaces and srt's seccomp filter. With Unix sockets open srt leaves
  that filter out, and an older or setuid bubblewrap cannot stop a command from making a user
  namespace of its own and undoing the wall. The runner tests this when it starts. Where a
  namespace can be made, it closes Unix sockets in its Copy walls, and says so when it starts and
  in `GET /api/v0/runners`. Where that does not hold either, it runs no Copy turn. macOS is not
  affected.

### Which folders are protected

- **Every folder but the agent's own, whether you added it or not.** The folders you add are shown
  in the cockpit; the wall does not need the list.
- **A home whose path holds `*`, `?`, `[` or `]` stops Copy turns on that machine.** srt reads such
  a path as a pattern, so the wall refuses to start.
- **The runner's own files are hidden from every walled turn.** Since 0.7.1 the runner keeps
  everything in a folder of its own (`~/.local/share/agentbus-runner`, or
  `$AGENTBUS_RUNNER_HOME`). Its `state/` half (its record, its sign-in, its folder list, the
  walls' files) is hidden whole. Its `work/` half holds the copies and homes, and a turn sees only
  its own there. `agentbus up` also hides its data folder from its runner's turns. A runner you
  start by hand beside `agentbus server` hides it with `-hide <control's data folder>`. Keep the
  runner's folder outside the data folder: a turn whose folders are inside a hidden one is refused.
- **A copy holds no `.git` of yours.** Below the top, no folder keeps a `.git`, on any backend: a
  nested repository, a submodule and a worktree made inside your folder keep their files but have
  no repository in the copy, and no `.git` a turn makes there reaches a changeset or Apply. A copy
  made by an older version is cleaned the same way when it is next used, or nothing runs in it.
  Turns and commands get none of git's own variables (`GIT_DIR`, `GIT_WORK_TREE`, `GIT_CONFIG_*`
  and the rest) from the runner's environment.
- **The copy's top gets a repository of its own**, whether your folder is a clone, a git worktree
  or a submodule. It has the folder's branch, commit, refs, uncommitted changes, and commit name
  and email, and its own copy of the objects. That repository has no link back to yours, no
  hooks, no worktree records, and none of your repository's other config or remotes, so `git push`
  from it fails and branches show no upstream. Not carried: filters (each runs a program of yours,
  so a file git-crypt or Git LFS filters shows as changed), reflogs, stash history, and a merge or
  rebase in progress. A repository whose objects are linked or borrowed from elsewhere
  (`objects/info/alternates`, a symbolic link in `.git/objects`), or that git cannot read whole,
  gets no repository in the copy. On a disk with no copy-on-write clones, each copy holds a full
  copy of the objects.

### Permission rules in Sandbox

- **The rules are a guard against mistakes, not a boundary.** They decide the command the agent
  writes. A program that runs other code (`python -c`, `sh` reading a file, an option that names a
  command) can run what a rule names. The wall still holds around it.
- **Ask works for plain commands** such as `git push origin main`. A Claude Code command chained
  with `;` or `&&`, or started with environment variables, is checked by Claude Code's own rules
  too, which can block it even after you allow it. AgentBus runs every command and tool call through
  one rules list, by name; the vendor's own rules still apply on top.

### How a copy is made

- A Copy's folder is cloned copy-on-write where the disk supports it, so a big `node_modules`
  costs nothing to copy: a clone on APFS, a reflink on xfs or btrfs. On ext4 a copy is a full copy.
- **On Ubuntu 24.04 and later, AppArmor allows user namespaces only to a program with a profile**,
  so the Copy wall needs one. Without it, Copy makes a full copy of the folder for each session,
  the slow path, and `agentbus up` says so in one line with the command that lifts it. The install
  script offers the profile when it installs into a folder only root can change:
  `curl -fsSL https://raw.githubusercontent.com/staysup/agentbus/main/install.sh | sudo AGENTBUS_INSTALL_DIR=/usr/local/bin sh`.
  The profile is `packaging/apparmor/agentbus`, also in each release archive. The fallback is
  `sudo sysctl kernel.apparmor_restrict_unprivileged_userns=0`, which turns the rule off for every
  program, so the profile is the better choice.

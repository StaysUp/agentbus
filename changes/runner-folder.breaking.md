- **The runner has its own folder.** It is `~/.local/share/agentbus-runner`,
  or `$AGENTBUS_RUNNER_HOME` (it must be an absolute path). Its record,
  sign-in and folder list are in `state/`, which no walled turn can read. Its
  copies and homes are in `work/`. `AGENTBUS_HOME` now names control's data
  folder only, and a runner never reads it. The same rule holds for
  `agentbus up`, `agentbus runner` and `agentbus join`. A runner started by
  hand beside `agentbus server` hides control's folder from its turns with
  `-hide <control's data folder>`; `agentbus up` does this on its own.
  AgentBus moves no data. Before you upgrade:
  1. Upgrade when nothing is running: the Machines page shows no running
     turns, so each runner has sent everything to control.
  2. With the old version, apply or close every open copy. Copies do not
     move: a turn of a session whose copy stayed behind ends failed and
     says so.
  3. Before you start the new version, move each runner's machine id and
     sign-in into its new folder, so it stays the same machine and its
     sessions keep taking turns. On the machine that runs `agentbus up`:

     ```sh
     mkdir -p -m 700 ~/.local/share/agentbus-runner/state
     mv -n ~/.local/share/agentbus/folders.json \
       ~/.local/share/agentbus/runner.json ~/.local/share/agentbus-runner/state/
     ```

     `agentbus up` refuses to start until you have, and prints the lines
     with your own folders. If both folders already hold these files and
     they name different machines or sign-ins, it refuses without printing
     any line: it names both sets, and you choose one and move the other
     aside. On a machine that ran only a runner, move the
     same two files from its old folder the same way.
  4. Upgrade and start AgentBus.
  5. Remove the old folders. First save any old copy that still holds
     changes, if step 2 missed one: each copy is a git checkout, and a copy
     whose `git status` lists files has work that was never applied. This
     keeps each one as a patch against its own commit:

     ```sh
     mkdir -p ~/agentbus-old-copies
     for c in ~/.local/share/agentbus-copies/ws_*; do
       [ -d "$c/.git" ] || continue
       [ -n "$(git -C "$c" status --porcelain)" ] || continue
       git -C "$c" add -N . && git -C "$c" diff --binary HEAD \
         > ~/agentbus-old-copies/"$(basename "$c")".patch
       git -C "$c" rev-parse HEAD >> ~/agentbus-old-copies/"$(basename "$c")".patch.base
     done
     ```

     Then, on the machine that runs `agentbus up` (use your `AGENTBUS_HOME`
     in place of `~/.local/share/agentbus` if you set one):

     ```sh
     rm -rf ~/.local/share/agentbus-copies
     cd ~/.local/share/agentbus && rm -rf runner \
       runner.json.replaced-* outbox finishes homes-made homes \
       walls blob-cache connector turn-folders sessions worktrees login.lock \
       logs/runner.log* logs/runs
     ```

     On a machine that ran only a runner, its old folder held nothing else:
     `rm -rf ~/.local/share/agentbus ~/.local/share/agentbus-copies`.
  Two installs on one machine: set both `AGENTBUS_HOME` and
  `AGENTBUS_RUNNER_HOME` for each.

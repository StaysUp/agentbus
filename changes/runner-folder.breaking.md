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
     move.
  3. Upgrade and start AgentBus. Each runner starts fresh, as a new machine.
     A runner on another machine needs `agentbus join` again; start it with
     the line join prints.
  4. Remove each old machine, now offline: on the Machines page, or with
     `curl -X POST -H "Authorization: Bearer $KEY"
     http://127.0.0.1:8787/api/v0/runners/<old id>/remove`.
  5. Remove the old folders. On the machine that runs `agentbus up` (use your
     `AGENTBUS_HOME` in place of `~/.local/share/agentbus` if you set one):

     ```sh
     rm -rf ~/.local/share/agentbus-copies
     cd ~/.local/share/agentbus && rm -rf runner runner.json \
       runner.json.replaced-* folders.json outbox finishes homes-made homes \
       walls blob-cache connector turn-folders sessions worktrees login.lock \
       logs/runner.log* logs/runs
     ```

     On a machine that ran only a runner, its old folder held nothing else:
     `rm -rf ~/.local/share/agentbus ~/.local/share/agentbus-copies`.
  Two installs on one machine: set both `AGENTBUS_HOME` and
  `AGENTBUS_RUNNER_HOME` for each.

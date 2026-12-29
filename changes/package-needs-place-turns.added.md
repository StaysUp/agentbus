- **A package can say which machines its agents run on.** A need in
  `needs.runner` can now be an operating system (`os: linux`) or a tool with a
  range of versions (`version: ">=2.1.300 <3"`), with its own words for each
  system under `platforms`. An agent made from the package keeps those needs in
  `from.needs`, and its turns run only on a machine that has all of them. A
  version counts when the machine's runner found it or a label on the machine
  says it. If no machine has it, `POST /api/v0/turns` answers 409 and says what
  is missing and how to get it. A turn that waits for such a machine says why:
  its `wait_reason` is `needs_unmet`. The package list has `runner_why`, what no
  one machine has. Agents you have now, and agents made without a package, keep
  running where they run. An agent made before this shows `needs_note` when its
  package has come to need more. What changes for you: an agent you make from a
  package from now on, `claude`, `codex`, `agy` and `opencode` among them, is
  refused a turn on a machine without its program. Before, the turn was made and
  then ended failed.

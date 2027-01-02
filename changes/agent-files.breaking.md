- **An agent's `memory` is now `files`.** A read of an agent lists each file's
  path, size and hash, and no text. No body of `/api/v0/agents` takes `memory`
  or `files`: write each file by itself. In a package, `memory` is now `files`.
- **A runner of 0.8.2 or older runs no turn of an agent that has files.** The
  turn ends failed and says to update AgentBus there. Update control first, then
  every runner.
- **If an agent of yours has texts in `memory`, run `upgrade083` once.** Stop
  AgentBus, install, run `upgrade083 ~/.local/share/agentbus` (or your
  `AGENTBUS_HOME`), and start again. It makes a file of each text and copies
  `jobs.db` first. Only the machine with the data folder needs it. With no such
  text there is nothing to do: `agentbus up` and `agentbus server` say so at
  start when a folder needs it, and change nothing in it.
- **A file's path may not go through a file the tool keeps,** such as
  `auth.json/notes.md`. Outside a skill, no folder in it may have a dot in its
  name, unless it ends in `.md`. `upgrade083` names each path that must change
  first, and then changes nothing.

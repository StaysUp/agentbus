- **An agent's `memory` is now `files`.** A read of an agent lists each file's
  path, size and hash, and no text. No body of `/api/v0/agents` takes `memory`
  or `files`: write each file by itself. In a package, `memory` is now `files`.
- **A runner of 0.8.2 or older runs no turn of an agent that has files.** The
  turn ends failed and says to update AgentBus there. Update control first, then
  every runner.
- **The texts an agent holds in `memory` are not carried over.** Save each one
  again with the `PUT` above. A home that has them keeps them as they are; a new
  home starts without them.

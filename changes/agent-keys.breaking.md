- **Upgrade your data once.** Stop agentbus. Run `upgrade073`, which comes with
  this release, with your data folder: `upgrade073 ~/.local/share/agentbus`.
  Then start again. It gives every agent a key and keeps every key as it was.
  An `on` whose key had been revoked is turned off: 0.7.2 refused what it
  delivered. The upgrade removes no files. Until you run it, this release does
  not start on the folder.
- **The way back.** The upgrade first copies `jobs.db` beside itself and prints
  the copy's name. Stop agentbus, put that copy in the place of `jobs.db`, and
  start the older version.
- **Every agent has a key of its own,** made with it. The agent's turns act with
  it, and every turn's record names it. It has no value, so nothing can use it
  from outside. `GET /api/v0/keys` lists it, and an agent's reply has `key_id`.
- **A revoke is simple.** The key and every key made below it are refused from
  their next use. Turns the key asked for still run, those that wait too: a turn
  acts with its agent's key. Stop them yourself after a leak (`SECURITY.md`).
- **A turn whose agent's key ended asks for no more work.** It finishes, but a
  turn, an apply or another folder job it asks for gets 403.
- **Your first key is the root.** Revoking it ends every key and every agent.
- **Removing an agent ends its key,** and every key and agent made below it. A
  turn that names it gets 403, not 400.
- **`made_by` is always a key.** For what an agent's turn made, it is that
  agent's key.

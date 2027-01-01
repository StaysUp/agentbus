- **A key can be given sight of another key's whole tree.** Put
  `{"action": "read", "on": "Tree::<key id or name>"}` in its allow list, and it
  reads all that key and the keys below it made, and will make. It works with
  every level and action, and in `forbid` and `except`. It counts only while the
  key above sees that tree too, and the keys below do not get it. Nothing
  changes for a key with no such line.
- **A key's row lists the keys that were given sight over it** (`seen_by`), by
  their ids alone and by their lines as they are now.
- **A machine that a key's list leaves out is not there for it.** No answer names
  it, counts it, or finds it by its name, its id or a folder on it. A turn, a
  session, a workspace or an event that ran there is told without the machine.

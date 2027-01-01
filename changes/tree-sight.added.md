- **A key can be given sight of another key's whole tree.** Put
  `{"action": "read", "on": "Tree::<key id or name>"}` in its allow list, and it
  reads all that key and the keys below it made, and will make. It works with
  every level and action, and in `forbid` and `except`. It counts only while the
  key above sees that tree too, and the keys below do not get it. Nothing
  changes for a key with no such line.
- **A key's row lists the keys that were given sight over it** (`seen_by`), by
  their ids alone.

- **A copy's checkpoints, forks and removal stay inside the copy.** The runner
  reads and changes a copy only within the copy's own folder, so nothing a
  turn does there can bring a file from outside into a checkpoint or a fork,
  or change a file outside.
- **A fork no longer takes git settings or objects from outside the copy**
  that a repo made in the copy points to.

- **Each machine reports what its runner's folder holds**, in `storage` on
  `GET /api/v0/runners`: copies, caches, temps, agent and session homes, the
  store, blob cache, logs, and anything nobody made, with free disk and a
  `low` mark under 8 GB. It is a report only: nothing is removed for it.

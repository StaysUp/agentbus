- **Each turn records its CPU time and peak memory.** A turn's `run.ended`
  and `GET /api/v0/turns/{id}` carry `resources`: user and kernel CPU time
  of the agent and the processes under it that ended before it, and the
  peak memory of the largest one. `run_command` commands are not in it. A
  turn whose runner was lost has none. Nothing acts on these numbers yet.

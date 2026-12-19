- **Model calls of other programs in a turn no longer read as its reply.** A
  `claude -p` the agent's shell runs, or a subagent, calls the model under a
  system prompt of its own. Its calls are now marked `side`, as a harness's
  checks are: still recorded with their cost, but never the turn's reply and
  never its end.

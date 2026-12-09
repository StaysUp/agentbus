- **A session's row shows its own agent**: `shell` for a command session,
  the session's agent for any other, never a turn's. `POST /api/v0/sessions`
  takes `agent`, and rows gain `agent_id`. A command session takes only
  command lines: an agent's turn in it is refused (409, or 400 with no
  agent), including in a `run_command` session from before 0.6.15. To ask
  an agent about a command, start a new session.

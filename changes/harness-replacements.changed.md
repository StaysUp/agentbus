- **Claude Code's background commands go to `run_command`.** A `Bash` call
  with `run_in_background` is refused at the gateway with a reply that names
  `run_command`, and recorded as a refusal; `Monitor`, `TaskOutput` and
  `TaskStop` are hidden on turns with AgentBus tools.

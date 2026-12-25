- **A Copy or Direct turn waits for no one again.** A command named by a
  variable, such as `$DIR/tool`, was held for a person and then refused, though
  no rule asked, and `run_command` refused it too. It now runs, unless one of
  your Forbid rules could be it.

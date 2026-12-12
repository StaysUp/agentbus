- **A run_command result no longer carries `reply_to`.** A command's result
  names no message its caller was given, as documented; it had been naming
  the shell turn's own message since run_command started asking for a turn.

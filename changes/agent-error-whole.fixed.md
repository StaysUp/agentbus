- **An agent's own long error is kept whole.** When an agent ended its turn
  with an error longer than a turn's `error` line (300 bytes), such as Claude
  Code's result with `is_error`, the rest was kept nowhere. All of it is now
  the last part of the turn's `error_tail`, up to that field's 2 KiB, with
  secrets hidden as in every error.

- **A large turn's record and end get through a slow connection.** A runner
  sends them, and the list of the turn's changed files, in requests of up to
  2 MiB, and one was cut after 10 s. On a slow uplink, or one that several
  turns share, a large one never got through: the turn stayed working, and
  Stop did not end it. A large request now gets more time. One cut off on its
  way is sent again: before, the runner could take it for control's refusal,
  and lose a part of the turn's record, its changes or its end.

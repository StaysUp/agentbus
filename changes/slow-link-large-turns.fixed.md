- **A large turn on a slow connection ends.** A runner sends control a turn's
  record, the list of its changed files and its end in requests of up to 2 MiB,
  and both sides cut one after 10 s. On a slow uplink, or one that several
  turns share, a large one never got through: the turn stayed working, and
  Stop did not end it. A large request now gets more time. One cut off on its
  way is sent again: before, the runner could take it for control's refusal,
  and lose a part of the turn's record, its changes or its end.

- **A runner frees its store of large turns again.** Control took 10 to 23 s
  to say what it lacked of a turn with thousands of events, past the runner's
  10 s, so the runner kept every large turn with "control could not be asked".
  Control now answers in a few queries, whatever the turn's size, and stops
  when the runner stops waiting. A turn kept for another reason now says which:
  control did not answer in time, could not be reached, refused the
  connection, or sent a reply the runner could not read. A runner trims only
  against a control of this version or later.

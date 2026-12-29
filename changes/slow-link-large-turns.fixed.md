- **A large turn's record and end get through a slow connection.** A runner
  sends them in requests of up to 2 MiB, and control cut a request after
  10 s. On a slow uplink, or one that several turns share, a large one never
  got through, and control answered the cut request as a bad one: the runner
  took that for control's refusal, and lost a part of the turn's record or its
  end. A large request now gets more time on both sides, and one cut off on
  its way is sent again.

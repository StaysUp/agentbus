- **A held tool call ends on time when the agent stops reading.** A ping
  the agent did not read kept the approval pending past its 60 seconds, for
  as long as the agent kept the connection open. The hold now ends at its
  deadline, the call refused with "no one answered in time" (#129).

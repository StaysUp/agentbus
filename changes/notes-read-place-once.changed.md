- **Waiting messages cost one read of the record, not one each.** Offering a
  running turn the messages that wait for it, and claiming them, read the
  session's workspace from the record once for each message, on every
  heartbeat; it is now read once for all of them. Which messages a turn is
  given is unchanged.

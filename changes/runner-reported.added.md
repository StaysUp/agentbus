- **`runner.reported` event** when a runner's report changes what a client
  reads: its first report, or a CLI's version, login or models. A cockpit
  reads the report again on it, and no longer waits up to its 30 s poll.

- **The next runner starts while the old one finishes its turns.** When
  `agentbus up` starts from another build, or a runner with `-finish-within`
  is sent SIGTERM and the next one is started beside it, new turns start on
  the next runner at once; the old runner's turns run to their end beside
  them and still count in the machine's turns at once. Under systemd a
  restart still starts the next runner only once the old one has left.
- **`agentbus record compact -runner -slot n`** compacts the record a runner
  left in `slots/n` of its state folder while it finished its turns.
- **Before going back to an older release, stop the runner first**: an older
  runner does not see a newer one running beside it.

- **On macOS a Copy turn records every write its wall refused.** Refused
  writes that reached the system log together were recorded as one, so a
  busy Mac could record few of a turn's refusals, or none. The wall now
  starts its command once it is reading the log.
- **A turn's record says when its list of refused writes may be
  incomplete** (`refused.incomplete` on its last `wall.refused`), when the
  wall could not read the system log whole. The turn runs as usual.

- **The runner manages its own disk.** Under its tight mark (15% of the disk
  or 20 GB free, whichever is less) it clears what rebuilds itself: temps and
  caches of copies with no running job, its blob cache, its store's free
  pages and its rotated service logs. A session's run log is never cleared
  to make room: it can't be rebuilt, so it goes only by the 30-day rule
  below. A copy's own files and unapplied work stay. Under
  its full mark (5% or 5 GB) it asks for no new turns; running turns, apply,
  discard and put-away carry on. The runner's storage report says `state`,
  `taking`, `why`, `freed_bytes` and `outside_bytes`.
- **Some clearing runs all the time, whatever the marks say.** A copy's
  caches and temps go after 24 hours with no turn there. A session's run log
  goes after 30 days unwritten. A job that runs keeps its files. The next
  turn makes what went again. Each removal is logged and counted in
  `freed_bytes`.
- **Session homes are kept.** The runner never removes a session's home,
  after a close or a put-away too. A home can hold a conversation that
  AgentBus cannot rebuild from its record: agy keeps its own in `.gemini`,
  and other agents keep their resume state there. A close can be undone, so
  a home goes only when a person removes it.
- **On macOS a copy counts only its own bytes.** A copy is a clone of the
  folder and shares its blocks, so ignored output such as `build/` no longer
  counts in full. Two limits: blocks that two copies share only with each
  other count in neither, so the figure is a lower bound; on Linux, reflink
  copies still count in full.
- **Runner protocol 17** for the disk marks: run the same release on
  control and every runner.

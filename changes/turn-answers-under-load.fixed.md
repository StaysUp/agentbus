- **Starting a turn waits less on a busy service.** The key check and the
  turn route's own reads no longer stand in line with every write, and the
  count of jobs ahead is one read instead of one per job. Under a polling
  cockpit and busy writers, the slowest answer in a load test fell from
  about 264 ms to about 68 ms. A turn's own request to start a turn no
  longer waits in that line for its token's check either. What writes still
  does: a key's last-used time, once a minute, and a session's first turn.

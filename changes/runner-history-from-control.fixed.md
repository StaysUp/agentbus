- **A runner no longer keeps a second copy of control's record.** A runner
  now reads a session's earlier turns from control. Once control holds a
  finished turn whole, the runner removes it from its own store. From start,
  beside its jobs, it removes what older runners left, turn by turn, only
  where control lacks nothing. The file stops growing; shrinking it is a
  maintenance step. Runner protocol is 15; control still takes runners of 13
  and 14, which keep their stores.
- **A turn whose history cannot be read from control does not start.** It
  ends failed and says to check that the runner reaches control.

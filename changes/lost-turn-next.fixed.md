- **After a machine is lost during a turn, the session's next message runs.**
  When it was already waiting, it could fail with "a turn is already running
  in this session": the queue let it go a moment before the record showed the
  lost turn as ended.

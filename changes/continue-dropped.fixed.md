- **A retry no longer runs over a stop or a newer turn.** After a vendor
  outage, AgentBus retries the failed turn later. That retry is now dropped
  when you stop the turn, or when its session gets a newer turn. The record
  says it was not needed, and why (#275, #281, thanks @sunit-dev1).

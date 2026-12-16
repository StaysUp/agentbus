A turn starts on a busy machine. Control's queue answered a runner's idle
requests for work by taking its one write connection each time, and handed
that connection to a random waiter, so a turn's start or heartbeat could
wait behind them without limit. An idle request now answers from a read,
and the write connection serves callers in the order they asked.

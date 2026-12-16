- **A reply the guard had to cut for its size fails that one call.** When the
  guard's held data (a tool call that never closes) passes its bound, the call
  is recorded as oversized instead of as a whole reply the agent never got.
  Before, the copy could still carry the terminal frame, so the exchange was
  recorded complete, with a tool call the agent was never handed.

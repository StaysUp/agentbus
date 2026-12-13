- **A body past 64 MiB is refused, not buffered whole.** A watched model
  request that big gets 413 and is sent nowhere; a vendor reply or quota
  answer that big, or an SSE line that never ends, fails that one call.
  Before, any of them could grow the gateway's memory until the process
  died, losing every turn it served.

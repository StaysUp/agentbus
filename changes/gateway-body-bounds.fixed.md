- **A body past 64 MiB is refused, not buffered whole.** A watched model
  request that big gets 413 and is sent nowhere, and the refusal is recorded
  under its turn. A vendor reply that big, a quota answer that big, or an SSE
  line that never ends stops the copy at the bound and fails that one call.
  Before, any of them could grow the gateway's memory until the process
  died, losing every turn it served.

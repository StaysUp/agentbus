- **Gateway bodies are bounded at 64 MiB as received**: a request
  larger than that is refused with 413, a guarded reply or single
  SSE frame larger than that is cut instead of buffered whole. A
  rewritten request (own replay) that grows past 64 MiB is refused
  by control's relay with 413, while a direct runner sends it;
  retrying the same turn fails the same way until it fits.

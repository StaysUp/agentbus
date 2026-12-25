- **See what work cost** with `GET /api/v0/costs?by=…`: by the key a turn acted
  with (`acting_key`), the key that started the work (`starting_key`), agent,
  session or turn, the most expensive first, over any time range. Calls with no
  known price are listed by model, never counted as 0. The first start after the
  upgrade builds an index for it: about 7 seconds on a record of 5 GB.
- **Claude Opus 5.6 and Sonnet 5.6 have prices.** Calls recorded before this
  release stay without one.

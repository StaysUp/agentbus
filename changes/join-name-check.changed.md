- **`agentbus join` checks `-name` before it asks control**: a name over 128
  bytes, not in UTF-8, or with an ASCII control character exits 2 and makes
  nothing.

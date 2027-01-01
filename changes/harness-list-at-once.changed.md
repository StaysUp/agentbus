- **The list of tools answers at once after a start**: `GET /api/v0/harnesses`
  no longer waits up to 15 seconds for a new machine's first report. It answers
  with the reports there are, names each machine still checking in
  `not_reported`, and marks a tool no machine has found yet `checking`, so it
  reads as not checked, not missing. Read it again on `runner.reported`.

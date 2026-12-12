- **Every turn names its key and its policy**, including turns an agent asked
  for, delivered results and retries. A runner cannot set them.
- **Settings changes and approval answers name who made them** (`by`).
- **Every call is priced at API prices**, subscription calls included. A call
  with no known price reads as unknown in every total, never $0.
- **`turn.started` says where its model came from**: `request`, `agent`,
  `session` or `harness`.
- **Search in a large session is faster**: a background index skips pieces
  that cannot match.

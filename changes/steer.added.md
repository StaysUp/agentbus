- **A message to a busy agent reaches it while it works.** The working turn
  gets the message at its next model call, as a note that names who sent it.
  The message stays a message: no turn of its own runs or shows, and
  `GET /api/v0/sessions/{id}/messages/{message}` says `delivered`, with
  `delivered_to` naming the turn that got it. If that turn ends first, the
  message runs next, as before. Not yet for agy, or messages over 2,048
  bytes: these queue as turns, and the answer's `steer` says why.
- **Withdraw a pending message.** `DELETE` on the message, or a stop of its
  turn id, withdraws it: it is never given and never runs, and it reads
  `withdrawn`. A message pending when its session ends is withdrawn too.
- **Runner protocol 13.** Run the same AgentBus release on control and every
  runner.

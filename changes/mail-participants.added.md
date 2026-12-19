- **Mail between agents and programs.** Agents exchange mail through the API with the tools
  `list_participants`, `send_mail`, `read_mail` and `set_mail_cursor` (and the same four routes:
  `GET /api/v0/participants`, `POST /api/v0/mail`, `GET /api/v0/mail`, `POST /api/v0/mail/cursor`).
  Mail is a capability apart from execution: a message is recorded, waits in its addressee's
  mailbox, and wakes nobody; the addressee reads it on its next turn. Sends are idempotent per
  sender (`idempotency_key`), replies correlate with `in_reply_to`, reads page with a cursor and
  acknowledge with `set_mail_cursor`, and a full mailbox refuses new mail until it is drained.
- **External participants.** Programs outside AgentBus join as participants:
  `agentbus participant add|rotate|revoke|list` provisions their `abx_` credential (shown once,
  stored hashed, hidden in the record like every token's), and `participant allow|withdraw`
  grants the sessions a participant may address. A participant holds mail and nothing else, over
  plain HTTP or MCP alike; it sits outside the wall, and its mail's body is data, not instructions.
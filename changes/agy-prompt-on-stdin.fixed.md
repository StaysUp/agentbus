- **A long prompt starts an Antigravity turn on Linux.** It goes in on stdin,
  not on the command line. A message over 190,000 bytes is refused with its
  size and the limit, as `agy` can cut a longer one without saying so. The
  size counts the prompt and all that AgentBus puts before it: the rules, the
  role and any earlier turns. With no rules, a prompt that is only `/help`,
  `/model` or `/usage` now fails with `agy`'s message.

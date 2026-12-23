- **An integration says when the service refused its token.** Adding one with
  a wrong token used to say the service could not be reached. Now the add, an
  agent's later calls and git each say which it was: the token was refused
  (401), the request was refused (403, which can also be a rate limit), the
  service could not be reached, or it answered in a way AgentBus does not read.

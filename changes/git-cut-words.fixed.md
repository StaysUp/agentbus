- **A push that breaks half way is recorded as broken.** When a turn's git went
  away during a push, the record could say that the integration's service
  answered with something that is not git's. It now always says that the request
  ended before it was whole.

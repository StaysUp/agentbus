- **Add an integration, then set its token.** Add GitHub from its package with
  `POST /api/v0/integrations`, then save a GitHub token as the secret
  `integration/github`. There is no second form and no repository to name. Until
  the token is set, the integration is not ready, says what it needs, and sends
  nothing. If GitHub refuses the token or does not answer within 30 seconds, the
  token stays saved and the answer says why.
- **A policy line decides each step:** `createIntegration` for the add and
  `setSecret` for the token. A Direct agent has both.
- **A token goes only to its package's own addresses.** The package fixes them,
  and no request can name another. A service at another address is another
  package.
- **The token decides which repositories agents reach.** GitHub's own rules
  limit pull requests, as they limit pushes. AgentBus keeps agents to no
  repository and no branch. This replaces what the 0.7.2 list says of pull
  requests (one repository, from `agent/*` onto `main`), which no release had.
- **`GET /api/v0/integrations` says whether each one is ready**, or why not, and
  lists the ones you can add.
- **Each call through an integration is recorded** with its repository, when it
  names one: a tool's call as well as git's.

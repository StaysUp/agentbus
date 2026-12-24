- **Saving a service's token adds its integration.** Save a GitHub token as the
  secret `integration/github`, and agents can use GitHub. There is no second form
  and no repository to name. If GitHub refuses the token or does not answer within
  30 seconds, the token stays saved and the answer says why.
- **A policy line decides who adds one:** `createIntegration`, which a Direct
  agent has too.
- **A stored token goes only to its package's own addresses.** To add a service
  at another address, send its token as `value` in `POST /api/v0/integrations`.
  The key needs `setSecret` too. Both are saved, or neither.
- **A new token for a service at another address** is refused until the save
  names the hosts it goes to, in `hosts`. The refusal lists them.
- **The token decides which repositories agents reach.** GitHub's own rules
  limit pull requests, as they limit pushes. AgentBus keeps agents to no
  repository and no branch. This replaces what the 0.7.2 list says of pull
  requests (one repository, from `agent/*` onto `main`), which no release had.
- **`GET /api/v0/integrations` says whether each one is ready**, or why not, and
  lists the ones you can add.
- **Each call through an integration is recorded** with its repository, when it
  names one: a tool's call as well as git's.

- **A session names its agent, a removed one too.** `GET /api/v0/sessions` and
  `/sessions/{id}` give `agent_name`, which stays after the agent is removed. A
  key that may not read the agent does not get it.

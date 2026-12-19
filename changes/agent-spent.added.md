- **Each agent says what it spent.** `GET /api/v0/agents` and
  `/agents/{id}` carry `spent`: the agent's turns, model calls and cost,
  over every session it started turns in. A call with no price makes the
  cost incomplete, never $0. Calls from before 0.6.14 count through their
  turn's start.

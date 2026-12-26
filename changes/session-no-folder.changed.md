- **`POST /api/v0/sessions` opens a session with no folder too.** Send `agent`
  alone. It was refused for an API key, and only a first turn could do it. Both
  now follow the same rules, and both take the agent by its id or its name.

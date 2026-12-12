- **A list of models no longer waits on a process the harness left running:**
  Antigravity's models on an API key held the request, and each one after it,
  until that process ended (#339).

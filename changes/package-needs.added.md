- **A package says what its agent may do.** An agent package can list the
  policy lines its role needs, under `needs.policy`. `GET /api/v0/packages`
  shows them before you make the agent, and the agent's own key gets them. Your
  key must hold each `allow` line. Send `policy` to use your own lines instead.
- **Agents you already have keep their keys as they are**, whatever a newer
  package lists.

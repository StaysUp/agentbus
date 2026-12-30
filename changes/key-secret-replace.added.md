- **An API key's secret can be replaced without ending the key**, with `POST
  /api/v0/keys/{id}/secret`. The old secret stops working at once, and the
  answer shows the new one, once. The key, the keys below it, its agents,
  cockpit sign-ins, sessions, automations and running turns go on. It works for
  the first key too. A `key.secret_replaced` event says which key, when and who
  asked. The data folder's `token` file is not changed: if the key in it no
  longer works, `agentbus up` now says so at its start.

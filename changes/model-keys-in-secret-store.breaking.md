- **Model keys moved to the secret store. Set each key again after
  upgrading.** Use `PUT /api/v0/secrets/model/<name>` with
  `{"value": "..."}` and `If-None-Match: *` (to replace one, `If-Match:
  "<version>"`, in quotes). The names are `openrouter`,
  `anthropic`, `openai`, `gemini` and `xai`. Until a key is set, a turn
  that needs it ends with a sentence naming the secret to set.
- **A value already stored under `model/<name>` before this release is used
  from now on.** Check `GET /api/v0/secrets` after upgrading.
- **`PUT` and `DELETE /api/v0/subscriptions/{name}/key` are removed.** They
  answer 410 with the route to use instead. `GET /api/v0/subscriptions`
  still shows in `api_keys` whether each key is set, and `env_keys` is gone.
- **Control no longer reads an OpenRouter key from its environment.** An
  agent's `key_env` names the variable its CLI reads. That variable holds
  only a placeholder.
- **Your old key files stay where they were.** They are
  `<data folder>/subscriptions/<name>.key.json`. AgentBus no longer reads
  them and does not remove them. They hold your keys in plain text, so
  remove them yourself once the new keys work.
- A key can be set and removed, never read back. Control sends each model
  call with the key on it, and only to that key's vendor.

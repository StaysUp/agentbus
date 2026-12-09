- **API keys replace the main token.** Every key is the same kind: a name and
  your authority, shown once, kept only as a hash. Any key can be revoked,
  the last one too (`/api/v0/keys`). Every call is recorded under the key's
  name. Your old token keeps working as your first key. A new install shows
  its first key once, on the terminal. Keep keys where you like.
- **`agentbus open` needs no key.** It asks `up` through a socket in the data
  folder that only your OS user can open, with a proof read from the data
  folder, which no Copy or Sandbox turn can read. Run it on the machine to sign in
  again, even with every key revoked. Each sign-in is a key named after the
  browser and the day, which you can revoke.
- **Upgrade to 0.6.15 when no turn is running.** Turn tokens are now signed
  with keys of their own, made at the first start, never from a key. A turn
  that runs across the upgrade loses its token and ends.

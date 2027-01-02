- **A key shared by its name opens.** With `getKey` on `Key::<name>`, a key that
  had the shared key in its list could get 404 on `GET /api/v0/keys/{id}` and
  `/made`.

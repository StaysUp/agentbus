- **Sessions have a status:** working, waiting-for-approval, answered,
  input-required, failed, rejected or stopped. Set one with
  `POST /api/v0/sessions/{id}/status`; an asker hears each final one once.
- **Session views show the status:** `GET /api/v0/sessions` (each row) and
  `GET /api/v0/sessions/{id}` carry `status` and `status_seq`, the status
  control's queue holds now, read in one go for the whole page.
  `session.status_changed` carries the same `status_seq`, so a client
  keeps the newer of the two.

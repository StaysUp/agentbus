- **A session says where it works.** `GET /api/v0/sessions` and
  `/sessions/{id}` show `working_folder` (its name and `ref`) and `runner`. Both
  are set as the session opens and never change. The record holds them as
  `session.folder`.
- **`workspace`, `sandbox` and `mode` on a session are deprecated,** and so are
  the `/api/v0/workspaces` routes, and `workspace` and `machine` on
  `POST /api/v0/sessions`. All of them work until 0.7.9.

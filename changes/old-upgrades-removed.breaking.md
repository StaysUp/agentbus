- **Upgrading from a release older than 0.7.0 means upgrading to 0.7.0
  first.** Start 0.7.0 once, then install this release. Control no longer
  brings an older record, settings or copy up to date at its start.
- **Control no longer copies its data folder or imports the settings files
  of 0.4** (`permissions.toml`, `instructions.md`, `agents.json`). Settings
  live in `settings.db` only.
- **A retired policy key is refused** like any unknown key, in a
  `PUT`/`PATCH /api/v0/settings/permissions` body and in a file: `edit`,
  `subagents`, `[agent_api] tools`, `isolation`, `unlisted` and the rest.
  Send the rules instead (`allow`, `ask`, `forbid`).
- **A copy made before 0.6.11 is refused**, never repaired: close its
  session and start a new one.
- **The machine id has one key, `machine`.** Runners and control no longer
  send or read `connector`, and `GET /api/v0/folders/{id}/home-files` no
  longer reads `?connector=`. Upgrade every runner with control.
- **`POST /api/v0/workspaces` no longer takes `sandbox`.** Send `mode`
  (`direct`, `copy` or `sandbox`). A body that still sends `sandbox` gets
  400, as any unknown field does.

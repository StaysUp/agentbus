- **Policy packages**: a package of kind `policy` holds a key's or an
  agent's rules (allow, forbid, budget), and `POST /api/v0/packages/check`
  checks one, naming any unknown level, action or resource. Every build lists
  five presets: `default`, `read_only`, `builder`, `poster` and `organiser`.
  Nothing reads them yet: no preset limits anything in this release.

- **A program can be checked and planned.** `POST /api/v0/programs` with
  `dry_run` reads a program's file and answers what adding it would make: its
  agents and whether each exists, its key's lines, its triggers, its tools and
  what is missing. It stores no program. Adding a program comes later. The package
  kind `program` passes `POST /api/v0/packages/check` too.

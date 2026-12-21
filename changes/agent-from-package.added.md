- **Make an agent from a package.** `POST /api/v0/agents` takes
  `from: {package}` and `with` (the package's inputs). Fields you send win
  over the package's. A wrong input is refused with its field named. The
  agent records once what it was made from: it carries
  `from: {package, version}`, read-only, and the create's `settings.changed`
  event carries the same under `package`. Nothing updates it later; a newer
  package is a new agent to make.

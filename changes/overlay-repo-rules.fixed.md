- **An overlay copy no longer records what git ignores as the turn's work**
  (#185). On Linux, where a Copy workspace is an overlay mount, a turn that ran
  `npm install`, `pytest` or `cargo build` put `node_modules/`, `__pycache__/`
  and `target/` into Review, and Apply wrote them into your folder. Apply also
  refused the whole turn when your own tools had rewritten one of those files
  meanwhile. The copy now asks git which files are the work, as a Copy
  workspace on macOS does, and has no limit of 200,000 files. Like a Copy
  workspace, it needs git on your `PATH` to open. A session made before this
  keeps what it recorded.

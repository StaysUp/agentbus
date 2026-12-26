- **A vendor sign-in under another name never goes into a session's home.**
  `home_files` knew a sign-in by its name only, so a hard link to codex's
  `auth.json`, or `~/.CODEX/auth.json` on macOS's case-insensitive disk, was
  copied. It is now known by its file: named, refused; in a folder, left out.
  So is `~/.claude.json`, which still gives its MCP servers under its own
  name, and a file that becomes a sign-in while the files are copied. If a
  sign-in is there but the runner cannot look it up, a turn with `home_files`
  is refused, saying which one.
  It covers the sign-in files AgentBus knows, and their other names, as they
  are when checked: not a sign-in copied elsewhere earlier, or one saved in a
  place it doesn't know.

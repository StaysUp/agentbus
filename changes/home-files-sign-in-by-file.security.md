- **A vendor sign-in under another name never goes into a session's home.**
  `home_files` knew a sign-in by its name only, so a hard link to codex's
  `auth.json`, or `~/.CODEX/auth.json` on macOS's case-insensitive disk, was
  copied. It is now known by its file: named, refused; in a folder, left out.

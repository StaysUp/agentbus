- **On a Mac, Copy and Sandbox turns run the developer tools' own `git`,
  `make` and `python3`** in place of the `/usr/bin` shims, which wrote a
  refused cache file and started slowly when HOME was changed. The folder
  goes just ahead of `/usr/bin` on PATH, so a Homebrew `git` still wins.

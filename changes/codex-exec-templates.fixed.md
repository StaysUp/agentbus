- **The command guard reads Codex `exec` calls inside template `${…}`
  expressions, and `\u{…}` and octal string escapes.** Before, a call inside a
  template literal or an escaped `cmd` ran without matching `Forbid` or `Ask`.

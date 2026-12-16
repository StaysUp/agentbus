# Change files

Each change adds one file here, instead of editing `CHANGELOG.md`. Two
changes then never edit the same file, so their applies do not clash.

Name it `<name>.<section>.md`, such as `agy-login.added.md`. The section is
one of `security`, `breaking`, `added`, `changed`, `removed` or `fixed`.

Write one line per change, starting with `- `. Say what a user sees. Wrap at
80 columns. The release page holds the detail.

```markdown
- **Antigravity's login is checked** on each runner, with `agy usage`.
```

At release, `tools/changelog-join.sh VERSION` moves every file here into
`CHANGELOG.md` under the new version, and removes them. RELEASING.md has the
step.

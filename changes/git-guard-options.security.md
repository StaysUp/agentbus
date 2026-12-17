- **Command guard treats `git --exec-path=<dir>` as opaque** and scopes git's
  data-only options (`-m`, `-S`, `-e`) to the subcommands that take a value, so
  `git rebase -m --exec=...` cannot skip a `forbid` or `ask` rule.

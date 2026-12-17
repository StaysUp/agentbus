- **A forbidden command in an `ssh -o "ProxyCommand=git push origin"` is
  refused**, as it already was in `ssh -oProxyCommand=...`: the value of a
  `NAME=VALUE` argument is now checked too (#532).

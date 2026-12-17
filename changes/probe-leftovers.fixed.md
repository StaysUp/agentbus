- **A runner's check of its CLIs leaves nothing running.** Antigravity's
  `agy usage` started a background updater that kept running after the check,
  and after the runner stopped. The runner now stops what each check started.

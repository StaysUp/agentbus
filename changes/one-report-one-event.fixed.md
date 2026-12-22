- **A runner's report lands once.** One report of a runner's CLIs records
  one `runner.reported`, not two, and a runner no longer lists its CLIs
  without `reported_at` while its first report lands.

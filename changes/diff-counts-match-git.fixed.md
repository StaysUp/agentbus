- **A change's diff and its line counts are git's own.** A file changed in many
  places, such as a lockfile with 519 lines added in 40 places, was shown as
  its whole middle removed and added again (+6202/-5683). The runner now asks
  the git in AgentBus's tools bundle for each diff, so the text and the counts
  are what `git diff` shows. A runner with no git says so on the preview
  (`diffs_why`) instead of showing a count.

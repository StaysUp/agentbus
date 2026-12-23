- **An agent is told when a discard reset its session's copy.** The changes
  nobody applied are dropped, but the conversation still shows them. The next
  agent turn is now told so, once. When the copy was also removed since, it
  reads one text that says both.
- **A turn that gets the earlier turns as text is no longer told that dropped
  files are there.** On every such turn, the text says after which turn the
  working folder was removed or reset, and claims only the files changed since.

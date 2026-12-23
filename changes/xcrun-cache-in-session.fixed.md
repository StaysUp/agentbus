- **git on macOS no longer fills a walled turn's record with refusals.**
  Apple's git shim keeps its cache of tool paths in the session's own cache
  now, not in the system's temp folder, which the wall refuses. Other
  writes there are still refused and recorded.

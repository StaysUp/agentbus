- **A file in a granted folder whose name holds a line break no longer
  removes one of the session's own files,** and one whose name ends in a
  tab and `mcpServers` no longer takes the session's own MCP servers out of
  its `.claude.json`. Such a name is left out of `home_files`.
  A session's record of `home_files` written by an earlier version is not
  read, since it may hold such a name split in two: files copied before the
  upgrade stay in the session's home when their grant is taken away.

- **A Claude Code session with many tools no longer fails its next turn's first
  calls.** After AgentBus was restarted, or a tool server was removed, the API
  could refuse every call with "Tool definitions/code execution functions cannot
  be mixed with other content". Claude Code then went on without tool search, and
  sometimes on another model.
  The last call Claude Code then tries was refused too, for an effort setting on
  an earlier message, and no longer is.

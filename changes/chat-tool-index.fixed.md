- **Parallel tool calls stay apart** when a Chat Completions stream gives them
  all index 0, or no index. They were recorded as one call with broken input.

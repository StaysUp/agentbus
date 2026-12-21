- An agy (Gemini) reply that used a built-in tool, such as Google Search or
  code execution, counts that tool's prompt (toolUsePromptTokenCount) as input
  tokens. Before, those tokens were dropped. A usageMetadata field the adapter
  does not know is now reported as schema.unexpected, as the other adapters do.

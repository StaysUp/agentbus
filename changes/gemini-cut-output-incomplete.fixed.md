- **A Gemini or Antigravity reply that stops before its finish chunk now
  reports its output token count as a lower bound** (`usage.output_incomplete`),
  as the Anthropic adapter already does. Earlier chunks can carry a usage count
  that is not final.

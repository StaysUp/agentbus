- **Claude Sonnet 4 and Opus 4 are assumed to hold 200k,** not 1M, when the
  id has no minor (`claude-sonnet-4-20250514`, `anthropic/claude-opus-4`), so
  own replay's history budget no longer overruns their window.

- **The record no longer grows with every call by a list the agent resends
  whole.** A large value in a model request's top-level fields is now kept
  once and named by its hash, as the conversation is. A runner sends it the
  same way (runner protocol 14); control still takes runners on 13. Calls kept
  before read as they did.

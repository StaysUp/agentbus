- **A hook that calls the model before the agent no longer takes over the
  turn.** The turn's own line is now the one whose requests carry the
  person's message. A program that calls first, such as a hook, is a side
  call, and the agent's calls stay the turn's reply (#544).

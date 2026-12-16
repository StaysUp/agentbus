- **A message sent after a Discard is no longer given to the turn the discard
  drops.** With a turn still working, a message sent after a discard, update
  or close of the workspace was asked for went to that turn as a note: the
  discard then dropped what the turn did with it, and nothing ran afterwards.
  The message now waits behind it, as a turn does, and runs after the discard.

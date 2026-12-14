- **A long session keeps what you told a working turn.** A message sent to a
  session while its turn works is given to that turn as a note. Once the
  history budget summarised that turn, the message was gone from the
  conversation, and so were AgentBus's own notes to the turn. The turn's log
  in the summary now keeps both, for Claude, Codex and OpenCode. A turn that
  was given many, or that many command lines ran after, keeps the newest of
  each kind, and a line says how many earlier ones are left out, so its log
  stays small enough to keep.

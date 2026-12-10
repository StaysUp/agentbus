- **An agent's shell turns sent at once to one new session** queue one turn;
  the others are refused with 409, as a shell turn in a session that already
  has turns is. A retry with the same key that overlaps its first request gets
  that turn, not 409.

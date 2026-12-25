- **A command started after a stop is stopped too.** A script that catches the
  stop can start another command. That command heard nothing until the turn was
  forced to end, and could use up the whole wait. It is now asked to stop soon
  after it starts.
- **A package's link takes no `'`,** as it takes no other quote.

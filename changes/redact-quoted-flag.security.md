- **A secret after a flag is hidden in a quoted command too**: error text such
  as `['mysql', '--password', '...']`, as Python, Node, Ruby, Rust, Go, JSON,
  PowerShell and the shells print a command, kept the value. Whatever quoted
  argument follows the flag is hidden with the rest of the text, another flag
  too.

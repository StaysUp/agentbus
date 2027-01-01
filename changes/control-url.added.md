- **Control behind an HTTPS proxy**: `agentbus server -url
  https://control.example` (and `up`) tells control the address people open it
  by. Control stays on loopback, answers to that name, and takes a sign-in from
  that origin only, scheme and port too. A refused Host says to set `-url`.

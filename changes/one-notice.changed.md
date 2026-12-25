- **Everything AgentBus adds to a turn has one first line**, such as
  `[AgentBus notice: result, from agent Reviewer]`. It says what it is (a
  result, a command result, a retry, a note or context) and who it is from. A
  program that looked for `[AgentBus] This message is from AgentBus` or
  `[AgentBus] A note` looks for `[AgentBus notice:` instead. Notices already in
  the record stay as they were.
- **A turn is told its working folder and its runner**, in place of its mode. A
  turn in a copy is still told that it works in one.

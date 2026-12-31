- **A key no longer sees what another key made.** Before 0.8.0 a key that might
  read, read everything. Now it sees and acts on what it and the keys below it
  made, and on nothing else. **With one key nothing changes for you**, and your
  agents still see, ask, review and stop each other: an agent also sees the
  agents, sessions, automations and keys made by the key that made it. What stops
  working until you share it:
  - An agent no longer sees what another agent made by itself: a session that
    one opened, or an agent it made. Nor does it see what a key above its maker
    made.
  - On a control with several keys, a person's key no longer lists, reads,
    sends to or stops the agents, sessions, turns, events, costs, workspaces
    and automations of another key. By name or id they are answered as things
    that are not there (404).
  - The same holds for the keys themselves. `GET /api/v0/keys` lists the caller's
    own key and those below it, and any other key, one above it too, answers 404.
    A key still reads the ids of the keys above it on its own row. A refusal by a
    line of one of those names its id, and no longer quotes the line. Events and
    lists leave out a key the reader does not see.
  - An automation or a timer that starts an agent its key does not see is
    refused.
- **To share, name the thing on the key that made it.** An allow line with an
  `on`, such as `startTurn` on `Agent::Codex`, shows that agent to every key
  below that key, for the actions it names. A line with no `on`, or on another
  key, shares nothing. A key is shared with `getKey` on `Key::<name>`. A key with no allow list may do everything; its first
  line ends that, and the reply says so in `warnings`.
- **Sharing to read shares nothing else.** A key that may only read a session
  sends no turn and no timer to it. Share `startTurn` on it for that, and
  `runShell` for commands.
- **Sessions from 0.7.8 and before** are shared by the key that opened them, as
  the record shows it. Where the record cannot show which of a session's keys
  opened it, no line shares it. Its own keys, and those above them, still see it.
- **An agent's name may no longer look like an agent's id**, `a_` and 16 hex
  digits. Making or renaming one so is refused. An agent that already has such a
  name keeps it and works. Name it by its own id in requests, automations and
  timers, or rename it.
- The root key sees everything, so a person who signs in with it sees what they
  saw before.

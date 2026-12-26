- **Archiving a session archives the sessions it opened,** at any depth, and
  the commands it handed over. The rules are the same for each: turns already
  sent run first, its own files go, its history stays, and you can bring each
  back on its own. A copy or scratch that an open session outside them uses
  stays. The upgrade archives nothing. A session's row names the one that opened
  it: `opened_by`.
- **A result no longer brings an archived session back.** When work it asked for
  ends later, the result stays in the record and starts no turn. A message still
  brings the session back.

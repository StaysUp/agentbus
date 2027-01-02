- **Update control first, then every runner.** An older runner cannot tell a turn
  its rules, so such a turn ends failed there and says to update it.
- **A key's `version` now counts changes of its rules too,** and `policy` may be
  left out of `PATCH /api/v0/keys/{id}` when you send `rules`.
- **Two of an agent's files may not have names that one disk takes for one,** such as
  `S.md` and `ſ.md`, or an accent stored in two ways. An agent that has such a
  pair ends its turns failed, saying so, until you edit it.

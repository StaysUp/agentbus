- **Update control first, then every runner.** An older runner cannot tell a turn
  its rules, so such a turn ends failed there and says to update it.
- **An Antigravity turn ends failed when its tool would leave instructions
  out.** It reads 24,000 bytes of one file and about 60,000 of all of them, and
  cut the rest without a word. The turn says what to shorten.
- **A key's `version` now counts changes of its rules too,** and `policy` may be
  left out of `PATCH /api/v0/keys/{id}` when you send `rules`.

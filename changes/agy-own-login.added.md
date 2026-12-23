- **An Antigravity agent with its own home (`home: agent`) runs on its
  home's own login only**, never yours: agy keeps the login in a file in
  the home. It runs once someone runs its home's line on each machine it
  runs on. `GET /api/v0/runners` lists each home's line under `logins`;
  until then its turns end with a sentence that names the line.
- **Each home's sign-in line runs as the agent's turns there do**: it
  starts with `env -u` for every variable they run without, and sets what
  they set. For agy, the SSH variables are removed, since they change where
  it stores the login, and D-Bus is off, so a sign-in over SSH stores the
  login where the turns look.

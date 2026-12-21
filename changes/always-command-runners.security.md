- **"Always" on `uv run pytest` allows that command only.** It allowed
  `uv run`, so any command run through it was no longer held. The same holds
  for `poetry`, `pipenv` and `pdm run`, `npm` and `bundle exec`, and `pnpm`
  and `yarn` `exec` and `dlx`.

- **A turn's `POST /api/v0/turns` with no folder opens the new session where
  the asking turn works.** In 0.7.5 it got an empty scratch when the asking turn
  worked in a folder. It also needs `createSession` on the asking turn's key
  now: a key that forbids that gets 403. A call made with an API key still works
  in scratch.

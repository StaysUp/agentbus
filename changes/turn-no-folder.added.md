- **An agent and a prompt start work.** `POST /api/v0/turns` needs no folder:
  the turn opens a session that runs in scratch, a folder its runner makes, on
  the first free runner that has the agent's harness. The session stays on that
  runner, and its row names it as `runner`, with no workspace and no mode. A
  session it opens by asking shares the scratch, which goes when the last open
  session that works in it is archived. Every runner must be on this release to
  take such a turn; an older one keeps taking the others.

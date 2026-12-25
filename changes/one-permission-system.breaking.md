- **No tool call waits for you.** A call runs or is refused at once. Approvals
  are gone: `GET /api/v0/approvals` and `POST /api/v0/approvals/{id}` answer
  404, and a turn is never `waiting-for-approval`. To see something before it
  goes out, let the agent end its turn with a draft, and ask an agent that may
  send it.
- **The rules list is gone.** Allow, Ask and Forbid in Settings decide nothing
  now, and their routes, `/api/v0/settings/permissions`, answer 404. Rules you
  stored stop applying, and nothing tells you so at the start. If you had any,
  write the limit as a line on the agent's key:
  `{"forbid": [{"action": "startTurn", "on": "Agent::**"}]}`.
- **AgentBus reads no shell command.** A Forbid on `git push`, say, has no
  successor for a push with your own credentials: the box limits what an agent
  writes, not what it runs.
- **Sandbox is gone.** A Sandbox agent, and a Sandbox workspace, is now Copy, in
  the same wall. A request with `"mode": "sandbox"` gets 400.
- **In the box each tool's own permission checks are off.** The box is the
  limit. Before, a Sandbox turn kept them on.
- **Agents may apply is gone.** A Direct agent applies only the copies its own
  session made, as with that switch off. The line `forbid applyWorkspace` on its
  key stops that too.
- **Three settings stay and have no route:** `home_files`, the history budget
  and the minutes before a copy is put away. They keep the values you set. To
  change one, do it before you upgrade.
- **Upgrade when no turn runs.** A call that waits for you at that moment is
  refused. Old approvals in the record can still be read.

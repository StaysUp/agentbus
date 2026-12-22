- **A session's copy belongs to its machine, not to a runner's sign-in.** A
  machine that signs in again (`agentbus join`, or a new enrollment) takes
  its sessions' next turns at once, with nothing to move. A machine removed
  and then joined again with the same data folder takes its sessions' new
  turns again; turns that were waiting when it was removed stay failed.
- Copies made under a 0.7.0 sign-in still take no turns after an upgrade:
  apply or close them first, as the 0.7.1 upgrade notes say.

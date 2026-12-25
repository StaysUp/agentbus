- **A key has a policy, and it decides.** A key starts with everything the key
  that makes it may do. Its policy only takes away: `allow` keeps only what it
  names, `allow: []` keeps nothing, and `forbid` wins. Every request must pass
  every key up to the root key, your first one.
- **Nothing you use changes by the upgrade.** Every key and every agent may do
  after it what it could before. Narrow them yourself, when you want to.
- **A refused call says why.** The 403 names the action, the line that refused
  it, whose act it was and the keys that decided. The record keeps it as
  `action.refused`, refused reads too.
- **A running turn keeps the lines it started with.** A change to its
  agent's key, or its end, reaches the agent's next turn. Press Stop to end a turn now.
- **`by_turn` names the turn** that asked for a key, beside `made_by`.
- **An agent's name may not hold `*`**, since a policy reads it as a pattern.
- **The event stream leaves out what a key may not read.** An event of no
  session, such as a key's change, goes only to a key that may read what it
  holds. A key with no lines taken away sees every event, as before.
- **A revoked key's open event stream closes,** within 15 seconds, and sends
  nothing recorded after the revoke. A changed policy holds on an open stream.
- **A refusal repeated within a minute is counted, not recorded.** The next one
  says how many were left out, in `repeats`.

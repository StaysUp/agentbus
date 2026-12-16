- **A rule no agent can apply is refused when saved**, with a reason that
  names the rule, the agents and why: `tool:Edit` or `tool:Write` (did you
  mean `tool:edit`?), `tool:read`, `tool:subagent`, `ask` on `tool:edit`
  (no agent can hold an edit), and commands the guard reads as other words,
  such as `a && b`. Before, they were saved and did nothing. Rules saved
  before are kept, and the policy lists them in `not_applying`.
- **"Always" adds only what the approval showed.** An approval lists every
  rule an always adds, in `rules`. `git -C repo status` suggests
  `git status`, not `git`, and a command with an option before its
  subcommand suggests no rule.

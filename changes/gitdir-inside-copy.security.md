- **Checkpoints ignore `.git` pointers, `commondir`, `core.excludesFile`, and
  metadata files inside a copy's `.git` that resolve outside the copy**, so a
  turn cannot make AgentBus read another repo's git config, index or exclude
  rules.

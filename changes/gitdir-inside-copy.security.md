- **Checkpoints ignore `.git` pointers, `commondir`, and `core.excludesFile`
  paths that resolve outside the copy**, so a turn cannot make AgentBus read
  another repo's git config, index or exclude rules.

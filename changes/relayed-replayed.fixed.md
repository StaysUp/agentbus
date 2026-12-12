- **A relayed turn's calls say how much history was resent.** A runner's
  call through control's relay (an API or OpenRouter key) was recorded with
  `model.requested.replayed` 0, though own replay had put the earlier turns in
  front of it (#43).

- **Asks can hold part of the cost cap.** With `[limits] hold_usd_per_turn`,
  each asked turn holds that much of `max_cost_usd_per_tree` until it ends, so
  asks made at once can no longer all start on the same remainder. 0 (the
  default) is off.

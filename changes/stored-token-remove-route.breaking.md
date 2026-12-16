- **Old stored tokens are no longer listed or removed.**
  `DELETE /api/v0/subscriptions/{id}` is gone, and `GET
  /api/v0/subscriptions` no longer has `left_at`. A token file Connect kept
  on control before 0.6.11 stays in the `subscriptions` folder of control's
  data folder. AgentBus never reads it. Remove it by hand if you want it gone.

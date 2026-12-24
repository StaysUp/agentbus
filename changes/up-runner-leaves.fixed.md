- **The runner that `agentbus up` starts leaves when `up` stops during a
  restart.** It could stay behind and keep trying to reach the stopped `up`.
  Since 0.7.1 a restarted runner waits for a control that does not answer.
  The one `up` starts now stops instead, and an `up` that still runs starts
  the next one.

- **The record tells of machines asking to join and coming back**:
  `runner.asked` when a machine asks to join, `runner.declined` when that
  request is refused, withdrawn or expires, and `runner.back` when a runner
  that was gone asks for work again. A cockpit follows its Machines page on
  the event stream instead of polling. `agentbus join` withdraws its request
  on Ctrl-C (`DELETE /api/v0/runner/login`). `runner.gone` is now found from
  control's queue, so a restart of control neither repeats nor loses one;
  a runner's `runner.gone` and `runner.back` always take turns.

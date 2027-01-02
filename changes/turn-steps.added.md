- **A turn says where its start went**: `GET /api/v0/turns/{id}` shows
  `taken` beside `asked` and `started`, and `start_steps` and `call_steps`:
  how long the runner took to tell control, read the history, set up the
  homes and the folder, and prepare the first model call. `run.started` and
  that call's `model.requested` carry the same `steps`. The runner's service
  log has a `turn.step` line for each, and `prepare_ms` on each model call's
  line. Update control first, as always. An older runner's turns show no
  steps.

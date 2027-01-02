- **The log of earlier turns points at their words**: it sent the model to a
  turn's `/record`, which holds neither the message nor the reply. It now names
  `/api/v0/turns/<turn>` for those, and `/record` and `/tools` for the rest. So
  does the note on a turn whose harness compacted its context.

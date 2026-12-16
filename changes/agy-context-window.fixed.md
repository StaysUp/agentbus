- **An Antigravity turn's context is measured against Gemini's 1M window.**
  The gemini adapter keeps no request body, so the view found no model and
  used the 200k fallback: a turn 30% full read 150%. The window now takes the
  model the reply names when the request is not kept.

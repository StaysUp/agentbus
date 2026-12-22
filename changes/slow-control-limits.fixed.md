- **A slow control no longer fails a runner's work.** A finish waits for control
  however long it takes, instead of answering 503 after 5 seconds; a runner's
  calls no longer give up after 10 seconds; and a restarted runner waits for
  control, as its other calls do, instead of stopping when its first call or
  report was not answered.

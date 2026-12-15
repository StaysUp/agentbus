- **A turn you started is no longer lost when your machine sleeps** (#183). If
  your machine slept, or control stalled, for more than half the 30 s lease
  while a turn ran, control found the lease run out the moment it woke and ended
  the turn `runner_lost`, though control and its runner both came back. Control
  now adds the time it was away to the lease of each attempt that still had one,
  as it already did when it starts. A runner that stops answering still loses
  its turn, and so does one whose own machine sleeps while control runs.

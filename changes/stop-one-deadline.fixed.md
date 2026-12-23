- **Every end of a turn or command has one deadline.** A process that ignores
  SIGTERM could get a second grace period, or a third, when a turn or command
  was stopped, its runner stopped, or a turn ran on after its result. Now all
  it started gets SIGTERM when the end begins, also a process that detached
  itself, and SIGKILL when the one grace period ends. The end of a
  command begins when its shell exits, also when a process it left still holds
  its output; that process had a grace period of its own before.
- **The end of a turn cannot hang on a paused parent process** where the runner
  runs in its own user namespace on Linux. It waits for a listing of processes
  until 5 seconds after its deadline at most. When none came, the runner's log
  says so on a `run.unswept` line, and the runner's sweep looks again within
  about a minute.
- **A turn's end does not wait on a process that has already ended** where
  nothing reaps it, as in a container with no init process. It waited 5
  seconds.
- **On Linux, a process whose main thread has ended is still stopped** while
  its other threads run. It read as ended, so a turn's end could leave it.

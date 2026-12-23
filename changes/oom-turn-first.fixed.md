- **On Linux, when the machine runs out of memory, the kernel picks a turn's
  process before the runner.** Every process of a turn or command is ahead of
  the runner for the kernel's own memory killer; a service such as
  systemd-oomd or earlyoom picks by rules of its own. A failed turn says when the
  kernel stopped a process for memory while it ran. A runner run by systemd
  needs `OOMPolicy=continue` in its unit; the README shows one.

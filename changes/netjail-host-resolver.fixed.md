- **A Sandbox agent can no longer resolve names through the host's resolver.** A network
  namespace has no route, but glibc's NSS `resolve` module asks systemd-resolved over a Unix
  socket, which the namespace does not close. The agent's mount namespace now hides the host's
  resolver socket (and nscd's) with read-only mounts, and `CAP_SYS_ADMIN` leaves its bounding set
  so a root agent cannot undo them. A resolver started after the agent is not covered.

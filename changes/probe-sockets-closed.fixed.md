- **A runner in a container with a read-only /proc/sys now tries the wall with
  Unix sockets closed** where the open one does not start, and offers Copy and
  Sandbox, with Unix sockets (Docker, ssh-agent) closed, when that wall holds.
  Before, it said srt could not start a wall.

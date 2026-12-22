- **A runner no longer learns whether another session's files exist.**
  Asking control which blobs it lacks now answers "missing" for any blob
  outside the runner's own jobs, held or not. The runner sends such a file
  again, and control keeps it only when its content has the hash it was
  sent with.

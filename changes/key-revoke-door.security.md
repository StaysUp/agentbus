- **A revoked API key cannot write or keep streaming**: in-flight writes
  check the caller's key chain with the write and return 401 if revoked,
  and open event streams stop when their key or an ancestor key is revoked.

- **Setting a machine's turns at once answers with its delegated turns.**
  `PUT /api/v0/runners/{id}/turns-at-once` gave `delegated.at_once`, `busy`
  and `waiting` as 0, whatever they were. Approving a machine gave `at_once`
  as 0 too.

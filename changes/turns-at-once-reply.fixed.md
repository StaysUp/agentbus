- **Setting a machine's turns at once, or a label on it, answers with its
  delegated turns.** `PUT /api/v0/runners/{id}/turns-at-once`, and `PUT` and
  `DELETE /api/v0/runners/{id}/labels/{label}`, gave `delegated.at_once`,
  `busy` and `waiting` as 0, whatever they were.

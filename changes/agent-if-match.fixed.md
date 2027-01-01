- **An agent's edit from an old read no longer undoes a newer one.**
  `GET /api/v0/agents/{id}` sends the agent's version as `ETag`, as do the
  replies of `POST` and `PUT`, and the list carries it as `version`. A `PUT`
  or `DELETE` that sends an older version in `If-Match` gets 412 and changes
  nothing; `*` replaces whatever is there, and an `If-Match` that is not one
  quoted version gets 428. A write without `If-Match` still works in this
  release and will be refused with 428 in a later one (#609). The version
  counts that agent's own changes, and is 0 for an agent saved before this
  release until its next one. Running an older release on the same data folder
  is not supported: its edits leave an agent's version as it was, so an edit
  from a read made before them can pass.

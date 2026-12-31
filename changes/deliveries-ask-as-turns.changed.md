- **An agent has replies delivered only where it may send a turn:** to its own
  session and those that belong to its key. Before 0.8.0 an agent in a folder
  could name any session it may read (`session` in `POST /api/v0/ons`), such as
  its person's own. A delivery an agent made there earlier now starts no turn,
  and the session's record says why (`delivery.refused`). What `ask_agent`
  delivers, and what a person's key delivers, does not change.

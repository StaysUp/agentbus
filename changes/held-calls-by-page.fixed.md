- **Session and turn lists no longer read every approval in the record** to
  show which turns wait for approval; they read only the listed turns'. This
  keeps the lists' cost flat as approvals pile up. It is a scaling fix, not
  the cause of slow session lists seen under heavy load.

- **A restarted runner on Linux stops what an ended turn left running again.**
  A runner in its own user namespace could not read the turn tags of
  processes its earlier start left, so its sweep stopped none of them. Its
  parent, outside the namespace, now reads them for it.

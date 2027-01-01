- **An on delivers a session's results only while its key may watch that
  session.** Before, one made before the upgrade to 0.8.0, or while the session
  was shared, went on delivering them. The session it delivers to now says why
  not (`delivery.refused`).

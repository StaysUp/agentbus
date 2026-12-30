- **A short credential after `Bearer` or `Basic` is hidden in error text,**
  a lowercase one too. The first word on the line that is not on a fixed list
  is hidden, so `Basic authentication failed` and `Bearer realm="api"` stay,
  and an ordinary word can go too. SECURITY.md has the list.

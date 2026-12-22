- **A vendor's echo of a credential header no longer reaches the record**,
  even when the credential came in a hop-by-hop reply header or was shorter
  than 16 bytes. A credential header's value of 8 bytes or more is hidden
  as a whole word, whatever its letters. A shorter one is hidden only next
  to its name, in the shape it was sent in (`sid=7031`,
  `X-Auth-Token: ab12`), never as a bare word. One echoed as a JSON number
  is hidden as the string `"[hidden]"`.

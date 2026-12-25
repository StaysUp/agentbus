- **A web page cannot sign in, or ask for a machine to join, through the tool
  server.** Those two routes refuse a page of another origin, and the join
  route any page. A call made with `call_api` did not say a page had made it,
  so they took it. It now does.

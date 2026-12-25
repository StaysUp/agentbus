- **An integration can have its server on the runner's machine.** Its package
  names an address there, such as `http://127.0.0.1:9010/mcp`. The runner of the
  turn that asks makes the call. AgentBus decides and records it first, as every
  call.
- **BrowserOS is a package.** Install the browser on the machine yourself, then
  add `browseros`. It takes no token. A key that only reads looks at open pages;
  opening an address, clicking and typing need `send`.
- **Adding one asks no machine.** Its tools are listed once a turn runs where the
  server is. Where nothing answers, a call fails and names the address and the
  runner.
- **An API key cannot call one.** Only a turn runs on a machine.
- **Update your runners too.** The runner protocol is 20. On an older runner such
  a call fails and says so. All else works as before.
- **If you write packages:** `http` is for an MCP server on loopback that takes
  no credential (`auth: none`). Every other address is `https`.

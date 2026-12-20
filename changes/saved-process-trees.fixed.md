- **A runner restarted mid-turn now stops what the turn left running**, once
  the turn has ended, including processes that carry no AgentBus tag. The
  runner saves each turn's process tree in its state folder. On macOS 13,
  Apple's own programs such as `/bin/sh` carry no readable tag, so the saved
  tree is the only way to find them; newer macOS (26) shows their tags.
  Still missed: an untagged program that left the turn's tree within 200 ms
  of starting, or whose parent ended while no runner ran.

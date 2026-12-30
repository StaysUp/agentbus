- **What is left of Copy mode is gone from the code, and nothing it left runs.**
  A session that worked in a copy still reads as before and takes no more turns.
  A turn or a command queued for one, by any earlier release, ends failed as it
  starts, and nothing runs in your folder. An agent saved in Copy mode still
  works in a session with no folder, and is refused on a folder.
- **These refusals answer 409 in place of 410,** in general words: "This
  session's workspace is of a kind this version of AgentBus does not run".
- **A queued turn with something this version does not know is not run.** This
  can happen after you go back to an older release. It ends failed and says to
  send it again. Before, AgentBus ran it without what it did not know.

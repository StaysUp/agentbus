- **Upgrade your data once.** Let your turns end, or stop them. Stop agentbus.
  Run `upgrade075`, which comes with this release, with your data folder:
  `upgrade075 ~/.local/share/agentbus`. Then start again. Until you run it, this
  release does not start on the folder.
- **Archived sessions are removed for good.** Their files went when you archived
  them. The program lists them and stops, with nothing changed. To keep one,
  start 0.7.4 again and bring it back. Then run the program with
  `-archived-are-removed`.
- **Sessions archived before 0.7.2 come back to the list.** That archive only hid
  them, and their files are there.
- **None of your agents may remove a session.** Each one's key gets
  `forbid removeSession`. Take the line off a key to allow it. An agent you make
  after the upgrade gets what its maker's key allows.
- **From before 0.7.4, install 0.7.4 first** and run its `upgrade074`.
- **The way back.** The program copies `jobs.db` beside itself and prints the
  copy's name. Stop agentbus, put the copy in place of `jobs.db`, and start
  0.7.4.

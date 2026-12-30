- **Every turn has a temp folder of its own,** with no box too, and so has a
  command it hands over. `$TMPDIR` names it. Two turns at once no longer meet in
  one temp folder, and nothing is left there: it goes when the turn ends. A turn
  with no box that kept files in `$TMPDIR` for its next turn, or for a command
  it hands over, must keep them in its working folder. The folders are in
  `/tmp`, or in the `TMPDIR` you set for the runner. A `GOTMPDIR` you set for it
  stays as it is for a turn with no box.

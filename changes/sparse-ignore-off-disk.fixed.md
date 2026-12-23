- **A copy of a folder in a partly checked-out repository follows all of the
  repository's ignore rules.** When a sparse checkout left a `.gitignore` off
  the disk, above the folder, in it or below it, or in a repository's top, the
  copy did not see it, so files a turn generated, such as Python's caches,
  counted as its changes. The copy now reads that file from the repository's
  index, as git does. Where a partly downloaded repository never fetched an
  ignore file for a folder you have on disk, the copy, or its update, is
  refused with a message saying so; running `git status` in the folder
  fetches it. For a folder not on your disk nothing is refused: if a turn
  makes it, its files count as changes, as before. With git older than 2.35,
  a repository's top with a sparse index opens as before, without these
  rules.

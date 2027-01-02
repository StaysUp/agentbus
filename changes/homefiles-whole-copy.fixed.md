- **A `home_files` copy that stops part way leaves no cut file** in the
  session's home (#1084): each granted file is written whole and renamed into
  place, so the next turn copies all of it.

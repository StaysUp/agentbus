- **A shell that reads its script from a pipe or a redirect is not known,** so
  Ask holds it and Forbid refuses it: `curl ... | sh`, `sh < file`,
  `bash /dev/stdin`, and `sudo`, `find -exec` or `sh -c 'sh'` fed a pipe (#300).

- **Apply no longer refuses a big file a Copy turn changed.** A file over
  256 KiB whose size changed, or that the turn removed, reached Apply without
  its Base hash, so Apply refused it as changed in your folder wherever its
  times could not show otherwise: on a disk that keeps times to the second
  only (a Mac folder shared into Docker, a network share, FAT), or for a
  file changed moments before (#130).

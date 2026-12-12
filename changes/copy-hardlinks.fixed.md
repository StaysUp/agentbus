- **A hard-linked file no longer takes extra disk space in a Copy workspace.**
  On a disk without reflinks, such as ext4, it was copied once per name (a
  32 MB file with 8 names took 257 MB); now it is copied once. (#93)

- **The record grows more slowly.** Control no longer keeps the copies a
  runner sends a call in (its manifest, and an older runner's whole top) once
  it has kept the call. The search index now covers only what search reads,
  and keeps no positions: on a test store it went from 628 MB to 9 MB. It
  rebuilds itself once after the upgrade. Old rows are not touched.
- **See the record's size.** `GET /api/v0/runners` has `record`: the disk
  its file takes, how many bytes it adds a day, the free space on its disk,
  and a warning naming the free space and the data folder when under 8 GB
  are free.

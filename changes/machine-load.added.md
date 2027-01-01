- **Each machine reports its memory and CPU**: how much memory it has left, how
  busy its CPUs are, and on Linux how often work waited for either. Read `load`
  on `GET /api/v0/runners/{id}`. macOS does not measure the waiting, so it is
  left out there. Upgrade control first, as always.

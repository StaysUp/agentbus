- **Control starts and lists faster on a large record.** A start's upgrade
  checks read only the events since the last start. The first session list
  after a start, and every turn list, read the replies' usage from an index
  instead of each reply. The first start of this build makes that index once,
  which on a record of a few GB takes some seconds.
- **The service log times each startup step** (`startup.step`, `startup.done`,
  `startup.first_fold`), so a slow start shows where its time went.

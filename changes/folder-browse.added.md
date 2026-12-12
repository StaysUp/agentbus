- **Browse and make folders on a machine through the API.** POST
  /api/v0/folder-lists lists the folders in one folder, starting at the home
  of the machine's runner. POST /api/v0/folder-makes makes a new folder.
  GET /api/v0/folder-checks/{id} reads the result of each. A new folder is
  not a session: start one in it with a typed folder, as before.

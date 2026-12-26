- **A turn's tool calls keep their error**: GET /api/v0/turns/{id}/tools now
  says a call failed when its result was stored before its request, or when
  calls share an id, as the turn's record already did.

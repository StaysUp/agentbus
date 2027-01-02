- **`GET /api/v0/harnesses` answers at once** after a start, listing
  machines that have not reported yet in `not_reported` and marking
  unchecked tools `checked: false` instead of waiting up to 15 seconds.

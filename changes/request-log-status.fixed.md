- **`logs/service.log` has a reply's own status** when the vendor sent an
  interim one (1xx) before it. It had the interim one, so a refused call read as
  `status=103`.

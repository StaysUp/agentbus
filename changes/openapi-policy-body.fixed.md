- The OpenAPI document no longer marks every policy key as required in the
  body of `PUT` and `PATCH /api/v0/settings/permissions`: a client sends only
  the keys it sets, as the service has always taken them.

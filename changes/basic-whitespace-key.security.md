- **An AgentBus key in a Basic credential is refused however its base64 is
  written.** Spaces, line breaks or other stray characters inside it,
  base64url, and `basic+` in a query no longer let the key reach a vendor.
  The value is read the way lenient decoders read it. Ordinary credentials
  still go through.

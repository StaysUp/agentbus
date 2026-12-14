- **Oversized gateway bodies are refused**: requests past 64 MiB get
  413; a reply past the bound is cut rather than buffered whole. A
  rewritten request (own replay) that grows past 64 MiB is refused
  by control's relay with 413, while a direct runner sends it;
  retrying the same turn fails the same way until it fits.

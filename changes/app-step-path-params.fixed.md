- **An app with a step on `getMessage` or `withdrawMessage` is refused when it
  is saved,** as one on `callContext` was. An app fills only `{id}` in a path,
  so such a step was saved and then failed with 404 on every call. An app
  saved before still fails: remove it.

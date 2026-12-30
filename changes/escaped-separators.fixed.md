- **Error text keeps secrets out after an escaped separator.** A token written
  right after a separator that is itself an escape (%3D or %3A in a URL,
  \u003d or \u003a in JSON, the hex digits any case) was left plain in error
  text, because the escape ends in a letter and the separator started no word
  boundary. Redaction now reads such an escape as that separator, one step
  more of the second reading it already uses for escaped spaces.

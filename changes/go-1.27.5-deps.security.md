- **Built with Go 1.27.5, klauspost/compress 1.20.5 and golang.org/x/text
  0.39.0.** A crafted zstd body sent to the gateway no longer panics its
  handler (GO-2026-6865). A file name with invalid UTF-8 no longer hangs the
  same-name check of a copy or an apply (GO-2026-5970). Go's fixes since
  1.27.1 are in too, most of them in `net/http`. File names now case-fold by
  Unicode 17.0 instead of 15.0. Building from source needs Go 1.27.5.

package store

// How the record holds bytes: as they are, or compressed with zstd when that
// is smaller. This file is the one place that writes and reads either form.
// A row that holds bytes says which form it is and how long the bytes are
// (held and size), so no reader guesses, and what is read back is always the
// raw bytes: hashes, sizes, the API and the runner protocol are of those.
//
// Prior art: Temporal keeps a data_encoding column beside each blob, and NATS
// JetStream a small header on each compressed block.

import (
	"errors"
	"math"

	"github.com/klauspost/compress/zstd"
)

// form is how a row holds its bytes.
type form int

const (
	heldPlain form = 0
	heldZstd  form = 1
)

// errHeld means a row's bytes are not what pack writes.
var errHeld = errors.New("store: kept bytes cannot be read")

// The coders hold no state between calls (EncodeAll, DecodeAll) and are safe
// for concurrent use. A window of 1 MiB bounds the encoder's memory.
var (
	zstdEncoder = func() *zstd.Encoder {
		e, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(1<<20))
		if err != nil {
			panic(err) // fixed options
		}
		return e
	}()
	// A decode never writes past the room it is given (unpack).
	zstdDecoder = func() *zstd.Decoder {
		d, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(4), zstd.WithDecodeAllCapLimit(true))
		if err != nil {
			panic(err) // fixed options
		}
		return d
	}()
)

// holdMin is the length under which bytes stay plain without a try: a zstd
// frame of so few is no smaller.
const holdMin = 64

// pack is the form b is kept in, and the bytes to keep.
func pack(b []byte) (form, []byte) {
	if len(b) >= holdMin {
		if z := zstdEncoder.EncodeAll(b, make([]byte, 0, len(b))); len(z) < len(b) {
			return heldZstd, z
		}
	}
	if b == nil {
		b = []byte{} // a NOT NULL column
	}
	return heldPlain, b
}

// unpack is the raw bytes of a row that says it holds size of them as f. It
// never makes more than size bytes, whatever b says.
func unpack(f form, size int64, b []byte) ([]byte, error) {
	switch {
	case size < 0 || size > math.MaxInt32:
		return nil, errHeld
	case f == heldPlain && int64(len(b)) == size:
		return b, nil
	case f == heldZstd:
		out, err := zstdDecoder.DecodeAll(b, make([]byte, 0, size))
		if err != nil || int64(len(out)) != size {
			return nil, errHeld
		}
		return out, nil
	}
	return nil, errHeld
}

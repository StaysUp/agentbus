// Package filestore keeps file contents for control, named by the SHA-256
// of their bytes: one content is kept once, whoever saved it. Which hash
// stands at which path of an agent's setup is not the store's to know; that
// stays in control's database. Nothing is ever removed from the store.
//
// Store is what control uses. Disk is its one adapter: a folder control
// hands it as an os.Root. A second adapter implements Store and passes the
// same tests (package filestoretest).
//
// It imports nothing of the module.
package filestore

import (
	"context"
	"errors"
	"io"
	"regexp"
)

// MaxSize bounds one file, in bytes: 1 MiB.
const MaxSize = 1 << 20

// Store keeps files by the hex SHA-256 of their bytes.
type Store interface {
	// Read answers the bytes of the file h, checked against h before they
	// are answered: ErrNotFound when it is not held, ErrDamaged when what
	// is held no longer has that hash.
	Read(ctx context.Context, h string) ([]byte, error)
	// Put keeps what r reads as the file h. It is checked
	// against h as it arrives and kept whole or not at all: ErrWrongHash
	// when its hash is another, ErrTooBig past MaxSize. A Put of a file
	// already held is not an error, and puts right one that was damaged.
	Put(ctx context.Context, h string, r io.Reader) error
	// Missing are the hashes of hs not held, in hs's order. It says a file
	// is there, not that it is sound: Read is where that is checked.
	Missing(ctx context.Context, hs []string) ([]string, error)
}

// Errors of the store, in fixed wording: none names a hash, a path or
// content. A call whose context ends answers the context's error.
var (
	ErrBadHash   = errors.New("filestore: not a file's hash: 64 lowercase hex digits")
	ErrNotFound  = errors.New("filestore: no file of that hash is held")
	ErrWrongHash = errors.New("filestore: the content does not have the hash it was put with")
	ErrTooBig    = errors.New("filestore: the file is bigger than 1 MiB")
	ErrDamaged   = errors.New("filestore: the file held under that hash no longer has it")
	ErrReading   = errors.New("filestore: the content could not be read to its end")
	ErrStorage   = errors.New("filestore: the store could not be read or written")
)

var hashShape = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Valid says h is a file's name: 64 lowercase hex digits.
func Valid(h string) bool { return hashShape.MatchString(h) }

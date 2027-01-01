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
//
// What is held at a hash's name is one file of at most MaxSize bytes with
// that hash. Anything else there (other bytes, a larger file, a link, a
// folder, a pipe) is damaged: Read answers ErrDamaged for it, never its
// bytes, and never waits on it. Read answers ErrNotFound only where Missing
// says the hash is missing.
//
// Every call answers its context's error when the context ended before the
// call's result was settled. A Put's result is settled when its file is at
// its name: from then on it says the file is kept, whatever its context.
type Store interface {
	// Read answers the bytes of the file h, checked against h before they
	// are answered: ErrNotFound when nothing is at its name, ErrDamaged
	// when what is there is damaged.
	Read(ctx context.Context, h string) ([]byte, error)
	// Put keeps what r reads as the file h. It is checked against h as it
	// arrives and kept whole or not at all: ErrWrongHash when its hash is
	// another, ErrTooBig past MaxSize. A refused Put leaves what was held
	// at h as it was. A Put of a file already held is not an error, and
	// puts right a damaged one, but where an adapter says it cannot (Disk:
	// a folder at the name). nil means the file is kept. After any error,
	// ErrStorage too, the caller does not know whether it is: it must Put
	// again, with a new reader, and must not take a later Missing that leaves h out as proof
	// that the file lasts.
	Put(ctx context.Context, h string, r io.Reader) error
	// Missing are the hashes of hs with nothing at their name, in hs's
	// order. It says something is there, not that it is sound: Read is
	// where that is checked. A hash a failed Put (ErrStorage) may have kept
	// can be left out; it is no proof that the Put succeeded.
	Missing(ctx context.Context, hs []string) ([]string, error)
}

// Errors of the store, in fixed wording: none names a hash, a path or
// content.
var (
	ErrBadHash   = errors.New("filestore: not a file's hash: 64 lowercase hex digits")
	ErrNotFound  = errors.New("filestore: no file of that hash is held")
	ErrWrongHash = errors.New("filestore: the content does not have the hash it was put with")
	ErrTooBig    = errors.New("filestore: the file is bigger than 1 MiB")
	ErrDamaged   = errors.New("filestore: the file held under that hash no longer has it")
	ErrReading   = errors.New("filestore: the content could not be read to its end")
	// ErrStorage is the store's own storage failing. After it a Put may or
	// may not have kept its file: the caller puts it again.
	ErrStorage = errors.New("filestore: the store could not be read or written")
)

var hashShape = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Valid says h is a file's name: 64 lowercase hex digits.
func Valid(h string) bool { return hashShape.MatchString(h) }

//go:build !unix

package homefiles

import (
	"errors"
	"testing"
)

func mkfifo(string) error { return errors.New("no named pipes") }

func limitFileSize(*testing.T, uint64) func() { return nil }

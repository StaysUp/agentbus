//go:build !darwin

package runner

import (
	"io/fs"
	"sync/atomic"
)

// fileBytes is the bytes fi takes on disk, by its blocks. A reflink copy on
// xfs or btrfs counts in full: reading which extents it shares needs FIEMAP
// per file, not done. An overlay copy is not walked (diskBytes).
func fileBytes(_ string, fi fs.FileInfo) int64 { return blocksOf(fi) }

// privateUnread is set when a file's own bytes could not be read; never here.
var privateUnread atomic.Bool

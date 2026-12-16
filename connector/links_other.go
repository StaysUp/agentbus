//go:build !unix

package connector

import "io/fs"

// otherNames is false where the system gives no link count.
func otherNames(fs.FileInfo) bool { return false }

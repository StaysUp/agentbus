package main

import (
	"os"
	"path/filepath"
)

// self is this program's path, for up to start its built-in runner as. ""
// when it cannot be found.
func self() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

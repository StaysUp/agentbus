package main

import (
	"fmt"
	"io"
	"os"

	"github.com/staysup/agentbus/packages"
)

// packagesUsage is what agentbus packages says when its line is not one it
// takes.
const packagesUsage = "usage: agentbus packages check FILE...   (each a package file in the registry's layout, such as agents/founder.yaml)"

// runPackages is agentbus packages: today only check, which runs the one
// package check (packages.CheckFile) on each file, as the API and the
// built-ins' loader do. The registry repository's CI runs it on every pull
// request. It needs no data folder and no running service.
func runPackages(args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 || args[0] != "check" {
		fmt.Fprintln(stderr, packagesUsage)
		return 2
	}
	failed := 0
	for _, name := range args[1:] {
		data, err := readAtMost(name, packages.MaxSize+1)
		if err != nil {
			fmt.Fprintf(stderr, "%s: cannot be read\n", name)
			failed++
			continue
		}
		if len(data) > packages.MaxSize {
			fmt.Fprintf(stderr, "%s: a package is at most %d bytes (64 KiB)\n", name, packages.MaxSize)
			failed++
			continue
		}
		p, err := packages.CheckFile(name, data)
		if err != nil {
			fmt.Fprintln(stderr, err)
			failed++
			continue
		}
		fmt.Fprintf(stdout, "%s: ok (%s %s, version %d)\n", name, p.Kind, p.Package, p.Version)
	}
	if failed > 0 {
		fmt.Fprintf(stderr, "%d of %d package files refused\n", failed, len(args)-1)
		return 1
	}
	return 0
}

// readAtMost reads at most n bytes of the file at name, so a file far past
// the limit is never read whole.
func readAtMost(name string, n int64) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, n))
}

// Command toolsum prints wall.Sum of a tools bundle unpacked in each folder
// it is given, one line each, as tools.lock takes it. tools/pack-tools.sh runs
// it, so the lock's sums and the wall's check are one function.
//
//	go run ./tools/toolsum DIR...
package main

import (
	"fmt"
	"os"

	"github.com/staysup/agentbus/wall"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: toolsum DIR...")
		os.Exit(2)
	}
	for _, dir := range os.Args[1:] {
		sum, err := wall.Sum(dir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "toolsum: %s: %v\n", dir, err)
			os.Exit(1)
		}
		fmt.Println(sum)
	}
}

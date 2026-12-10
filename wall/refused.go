package wall

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Refusal is one write the wall refused: the path, the operation as the
// kernel names it (file-write-create, file-write-data, file-write-unlink
// and the like) and the process's name.
type Refusal struct {
	Path, Operation, Process string
}

// RefusalsKept is the most refusals Refusals answers for one command; more
// is how many distinct ones there were past it.
const RefusalsKept = 20

// refusedFile is the file the launcher keeps the refused writes in, in the
// wall's own folder (launch.mjs).
const refusedFile = "refused"

// denyLine is srt's text of one kernel deny line: "process(pid) deny(n)
// operation path".
var denyLine = regexp.MustCompile(`^(.+?)\(\d+\) deny\(\d+\) (file-write[a-z-]*) (/.*)$`)

// Refusals reads the writes the wall in dir refused (Wall.Command's dir),
// as the launcher kept them on macOS: each distinct (process, operation,
// path) once, in the order first refused, at most RefusalsKept, and how
// many distinct ones there were past those. Only writes: a read the wall
// hides, a Mach service or a network call is not one. None on Linux, where
// the launcher keeps nothing.
func Refusals(dir string) (list []Refusal, more int) {
	f, err := os.Open(filepath.Join(dir, refusedFile))
	if err != nil {
		return nil, 0
	}
	defer f.Close()
	seen := map[Refusal]bool{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var v struct {
			Line string `json:"line"`
		}
		if json.Unmarshal(sc.Bytes(), &v) != nil {
			continue
		}
		m := denyLine.FindStringSubmatch(strings.TrimSpace(v.Line))
		if m == nil {
			continue
		}
		r := Refusal{Process: m[1], Operation: m[2], Path: m[3]}
		if seen[r] {
			continue
		}
		seen[r] = true
		if len(list) < RefusalsKept {
			list = append(list, r)
		} else {
			more++
		}
	}
	return list, more
}

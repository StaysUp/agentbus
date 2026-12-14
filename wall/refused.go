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
// and the like) and the process's name. Count is how many refused writes it
// stands for: each distinct path, by the same process and operation, that
// differs from Path only in a random part of its name (fixedPart).
type Refusal struct {
	Path, Operation, Process string
	Count                    int
}

// refusedFile is the file the launcher keeps the refused writes in, in the
// wall's own folder (launch.mjs).
const refusedFile = "refused"

// denyLine is srt's text of one kernel deny line: "process(pid) deny(n)
// operation path".
var denyLine = regexp.MustCompile(`^(.+?)\(\d+\) deny\(\d+\) (file-write[a-z-]*) (/.*)$`)

// Refusals reads the writes the wall in dir refused (Wall.Command's dir),
// as the launcher kept them on macOS (at most 1,000 lines a command): each
// distinct (process, operation, path) once, in the order first refused,
// with paths that differ only in a random part of a name as one, counted
// (Refusal.Count). Only writes: a read the wall hides, a Mach service or a
// network call is not one. None on Linux, where the launcher keeps nothing.
// How many of them reach the record, and which are expected, is the
// runner's (run.recordRefused): the wall decides nothing by them.
func Refusals(dir string) []Refusal {
	f, err := os.Open(filepath.Join(dir, refusedFile))
	if err != nil {
		return nil
	}
	defer f.Close()
	var list []Refusal
	at := map[Refusal]int{}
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
		key := Refusal{Process: r.Process, Operation: r.Operation, Path: fixedPart(r.Path)}
		if i, ok := at[key]; ok {
			list[i].Count++
			continue
		}
		at[key] = len(list)
		r.Count = 1
		list = append(list, r)
	}
	return list
}

// fixedPart is p with each random part of its last name put as "*": the
// key two refusals that differ only there share. A random part is a piece
// of the name, between dots, dashes and underscores, of letters and digits:
// three or more digits (a process id, a time: .claude.json.tmp.4182.17...),
// or six or more long with a digit in it (mktemp's XXXXXX: xcrun_db-SxFAMMG3,
// tar.md.8wO9VG). A word (config, settings) has no digit and is kept, and
// so is x86_64. Only the last name: a folder's random name makes a refusal
// of its own.
func fixedPart(p string) string {
	dir, name := filepath.Split(p)
	return dir + namePiece.ReplaceAllStringFunc(name, func(s string) string {
		digits := 0
		for _, c := range s {
			if c >= '0' && c <= '9' {
				digits++
			}
		}
		if (digits == len(s) && len(s) >= 3) || (len(s) >= 6 && digits > 0) {
			return "*"
		}
		return s
	})
}

// namePiece is one piece of a name between its dots, dashes and
// underscores (fixedPart).
var namePiece = regexp.MustCompile(`[A-Za-z0-9]+`)

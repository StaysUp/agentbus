package wall

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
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
// as the launcher kept them on macOS (at most 1,000 lines a command), and
// whether they may be incomplete: the launcher marks its file so first, and
// complete last only once its log showed both canaries and it kept every
// write denial, so a launcher stopped on the way, even by SIGKILL, leaves it
// incomplete (launch.mjs). A file whose first line is not that mark (empty,
// or its first write failed), and one that cannot be opened or read whole,
// are incomplete too (found in review 2026-12-16, t_d7ff4e20cb251abf). Each
// distinct (process, operation, path) once, in the order first refused,
// with paths that differ only in a random part of a name as one, counted
// (Refusal.Count). Only writes: a read the wall hides, a Mach service or a
// network call is not one. None on Linux, where the launcher keeps nothing.
// How many of them reach the record, and which are expected, is the
// runner's (run.recordRefused): the wall decides nothing by them. No file
// is no refusal and complete: on Linux, where nothing is kept.
// The runner reads it once the command has ended, for the record, and a
// turn's hint reads it while the command runs (run/wallhint.go): what the
// launcher has kept so far, marked incomplete until its end canary.
func Refusals(dir string) (list []Refusal, incomplete bool) {
	f, err := os.Open(filepath.Join(dir, refusedFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	if err != nil {
		return nil, true
	}
	defer f.Close()
	first, marked, complete := true, false, false
	at := map[Refusal]int{}
	seen := map[Refusal]bool{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var v struct {
			Line       string `json:"line"`
			Incomplete bool   `json:"incomplete"`
			Complete   bool   `json:"complete"`
		}
		err := json.Unmarshal(sc.Bytes(), &v)
		if first {
			first, marked = false, err == nil && v.Incomplete
		}
		if err != nil {
			continue
		}
		if v.Incomplete || v.Complete {
			complete = complete || v.Complete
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
	return list, sc.Err() != nil || !marked || !complete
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

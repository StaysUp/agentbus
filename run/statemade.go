package run

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/staysup/agentbus/harness"
)

// makeState makes each path of made (harness.StateMade) that state, the
// wall's state list, holds and that is missing: a file empty, mode 0644 (the
// mode codex keeps installation_id at), a name ending in "/" a folder, mode
// 0700. It runs before the wall is built, since on Linux the wall allows a
// path only when it is there (wall.rootedPaths). It never makes the folder
// that holds one: a person without that tool's folder gets nothing of it.
// Every part of Rel below Root but the last must be a folder that is no
// link, as the wall reads a state path (wall.Rooted), and the last is made
// with O_EXCL or mkdir, neither of which follows a link; whatever is already
// there is left as it is. It returns the Rel of each path it made. A path
// it cannot make is left: the harness then fails as it did before.
func makeState(made, state []harness.StatePath) []string {
	var out []string
	for _, m := range made {
		rel := strings.TrimSuffix(m.Rel, "/")
		folder := rel != m.Rel
		if m.Root == "" || !filepath.IsAbs(m.Root) || !filepath.IsLocal(rel) ||
			!slices.Contains(state, harness.StatePath{Root: m.Root, Rel: rel}) || !foldersHold(m.Root, filepath.Dir(rel)) {
			continue
		}
		p := filepath.Join(m.Root, rel)
		var err error
		if folder {
			err = os.Mkdir(p, 0o700)
		} else {
			var f *os.File
			if f, err = os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644); err == nil {
				err = f.Close()
			}
		}
		if err == nil {
			out = append(out, rel)
		}
	}
	return out
}

// foldersHold says every part of dir below root is there, a folder, and no
// link: the way a path made in dir takes, with root trusted as it is.
func foldersHold(root, dir string) bool {
	cur := root
	for _, part := range strings.Split(dir, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil || !fi.IsDir() {
			return false
		}
	}
	return true
}

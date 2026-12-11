package folders

// Browsing a machine's folders, for a person or an agent picking a session's
// folder: List names the folders inside one folder, and Make makes a new
// one inside one. Both run on the folder's own machine, through a folder job
// (runner.FolderSide); control only asks. List reads directory entries and
// nothing else: no file is opened. Make registers nothing: the caller then
// types the new folder as any other.
//
// As code-server's Open Folder dialog does (from what we know of VS Code's
// simple file dialog, not read from its source): start at the home, show
// hidden folders, go up by the parent, and make a folder inside the one
// shown. As opencode's local list does (_references/opencode,
// packages/core/src/environment/local.ts): one readdir with each entry's
// type, the folder itself followed if it is a link. Unlike opencode's
// mkdir, Make never makes a missing parent, and never reuses a folder that
// is there.

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MaxName bounds a new folder's name, in bytes: the usual limit of a file
// name on Linux and macOS.
const MaxName = 255

// Why a folder cannot be made, one sentence each, naming no path.
var (
	ErrBadName    = errors.New("the new folder's name must be 1 to 255 bytes, not . or .., with no / in it")
	ErrExists     = errors.New("a file or folder of that name is already there; pick another name")
	ErrCannotMake = errors.New("the folder cannot be made by the user the machine's runner runs as")
)

// Listing is what List answers: the folder listed, as a cleaned absolute
// path, its parent ("" at the root), and the names of the folders inside it,
// sorted, hidden ones included. More: there were more than max, and the
// rest are left out.
type Listing struct {
	Path    string
	Parent  string
	Folders []string
	More    bool
}

// CheckName says why name cannot name a new folder, or nil.
func CheckName(name string) error {
	if name == "" || name == "." || name == ".." || len(name) > MaxName || strings.ContainsAny(name, "/\x00") {
		return ErrBadName
	}
	return nil
}

// List names the folders inside the folder at path, a leading ~ read as
// home (Expand): each entry that is a directory, or a link to one. It reads
// the folder's entries only, opens no file, and lists at most max names
// whose JSON strings take at most maxBytes in all (0: no bound), so the
// answer fits the body it is sent in.
func List(path, home string, max, maxBytes int) (Listing, error) {
	p, err := cleanFolder(path, home)
	if err != nil {
		return Listing{}, err
	}
	d, err := os.Open(p)
	if err != nil {
		return Listing{}, ErrUnreadable
	}
	defer d.Close()
	entries, err := d.ReadDir(-1)
	if err != nil {
		return Listing{}, ErrUnreadable
	}
	out := Listing{Path: p, Folders: []string{}}
	if p != filepath.Dir(p) {
		out.Parent = filepath.Dir(p)
	}
	for _, e := range entries {
		switch {
		case e.IsDir():
		case e.Type()&fs.ModeSymlink != 0:
			// A link is listed when it leads to a folder: one stat, no read.
			fi, err := os.Stat(filepath.Join(p, e.Name()))
			if err != nil || !fi.IsDir() {
				continue
			}
		default:
			continue
		}
		out.Folders = append(out.Folders, e.Name())
	}
	sort.Strings(out.Folders)
	if max > 0 && len(out.Folders) > max {
		out.Folders, out.More = out.Folders[:max], true
	}
	if maxBytes > 0 {
		size := 0
		for i, name := range out.Folders {
			b, _ := json.Marshal(name)
			if size += len(b) + 1; size > maxBytes {
				out.Folders, out.More = out.Folders[:i], true
				break
			}
		}
	}
	return out, nil
}

// Make makes the folder name inside the folder at parent (a leading ~ read
// as home), mode 0755 under the runner's umask, and answers its path. The
// parent must be there; a file or folder already of that name is refused,
// never reused.
func Make(parent, name, home string) (string, error) {
	if err := CheckName(name); err != nil {
		return "", err
	}
	p, err := cleanFolder(parent, home)
	if err != nil {
		return "", err
	}
	made := filepath.Join(p, name)
	if err := os.Mkdir(made, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", ErrExists
		}
		return "", ErrCannotMake
	}
	return made, nil
}

// cleanFolder is path expanded, cleaned and checked as a folder that can be
// read (Check).
func cleanFolder(path, home string) (string, error) {
	p, err := Expand(path, home)
	if err != nil {
		return "", err
	}
	if err := CheckShape(p); err != nil {
		return "", err
	}
	p = filepath.Clean(p)
	if err := Check(p); err != nil {
		return "", err
	}
	return p, nil
}

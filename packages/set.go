package packages

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

// The registry's packages, packed at release time (tools/pack-registry.sh,
// run by .goreleaser.yaml) in the registry's own layout: dist/agents/*.yaml.
// Git keeps only dist/.keep, so a source build carries no built-ins.
//
//go:embed all:dist
var embedded embed.FS

// Set is the packages control serves: today the built-ins this binary
// carries. Its methods are the store's three reads: list, get, and (in
// Parse) check. A Set is never changed once loaded.
type Set struct {
	list []Package // by kind, then name
}

// Builtin is the packages packed into this binary, each checked as the
// registry's CI checks it. A source build that was not packed has none. An
// error means a packed file fails the check: the release was packed from a
// registry this build cannot read.
func Builtin() (*Set, error) {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		return nil, err
	}
	return Load(sub, SourceBuiltin)
}

// Load reads every package in fsys, laid out as the registry repository
// is (agents/<name>.yaml), checking each with CheckFile, and marks them
// with source. A file other than a .yaml in a kind's folder is refused, as
// a file in no kind's folder is skipped: the README and the licence. Files
// whose names start with a dot (.keep, .gitkeep) are skipped.
func Load(fsys fs.FS, source string) (*Set, error) {
	s := &Set{}
	folders := make([]string, 0, len(Folders))
	for f := range Folders {
		folders = append(folders, f)
	}
	sort.Strings(folders)
	for _, folder := range folders {
		entries, err := fs.ReadDir(fsys, folder)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("packages: %s cannot be read", folder)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			name := path.Join(folder, e.Name())
			if e.IsDir() {
				return nil, fmt.Errorf("packages: %s: a kind's folder holds package files only", name)
			}
			data, err := fs.ReadFile(fsys, name)
			if err != nil {
				return nil, fmt.Errorf("packages: %s cannot be read", name)
			}
			p, err := CheckFile(name, data)
			if err != nil {
				return nil, fmt.Errorf("packages: %w", err)
			}
			p.Source = source
			s.list = append(s.list, p)
		}
	}
	sort.Slice(s.list, func(i, j int) bool {
		a, b := s.list[i], s.list[j]
		if a.Kind != b.Kind {
			return kindOrder(a.Kind) < kindOrder(b.Kind)
		}
		return a.Package < b.Package
	})
	return s, nil
}

func kindOrder(k string) int {
	for i, x := range kinds {
		if x == k {
			return i
		}
	}
	return len(kinds)
}

// List is the packages of kind, or every package for "", by kind then
// name. A nil Set has none.
func (s *Set) List(kind string) []Package {
	if s == nil {
		return nil
	}
	var out []Package
	for _, p := range s.list {
		if kind == "" || p.Kind == kind {
			out = append(out, p)
		}
	}
	return out
}

// Get is the package of kind named name.
func (s *Set) Get(kind, name string) (Package, bool) {
	if s == nil {
		return Package{}, false
	}
	for _, p := range s.list {
		if p.Kind == kind && p.Package == name {
			return p, true
		}
	}
	return Package{}, false
}

// Kinds are the kinds a package may name, in the order lists show them.
func Kinds() []string { return append([]string(nil), kinds...) }

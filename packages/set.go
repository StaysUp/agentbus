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
// Git keeps only dist/.keep, so a source build carries none of the
// registry's packages: only the framework's policy presets (presets/).
//
//go:embed all:dist
var embedded embed.FS

// Set is the packages control serves: today the built-ins this binary
// carries, and the policy presets every build carries. Its methods are the
// store's three reads: list, get, and (in Parse) check. A Set is never changed once loaded.
type Set struct {
	list []Package // by kind, then name
}

// Builtin is the packages packed into this binary, each checked as the
// registry's CI checks it. A source build that was not packed has none. An
// error means a packed file fails the check: the release was packed from a
// registry this build cannot read. The policy presets are in it, packed or
// not (Load).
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
//
// The framework's policy presets (Presets) are in every set, read first
// through the same check, with source framework. A policy in fsys named as
// a preset replaces it, whole and never merged, with fsys's source: a
// company may ship its own default (DESIGN_policy_on_keys.md, section 1).
func Load(fsys fs.FS, source string) (*Set, error) {
	s := &Set{}
	if err := s.load(presets(), SourceFramework); err != nil {
		return nil, err
	}
	if err := s.load(fsys, source); err != nil {
		return nil, err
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

// load adds every package in fsys to s, marked with source. A policy of the
// same name as a framework preset replaces it; any other package of the
// same kind and name as one already in s is refused.
func (s *Set) load(fsys fs.FS, source string) error {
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
			return fmt.Errorf("packages: %s cannot be read", folder)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			name := path.Join(folder, e.Name())
			if e.IsDir() {
				return fmt.Errorf("packages: %s: a kind's folder holds package files only", name)
			}
			data, err := fs.ReadFile(fsys, name)
			if err != nil {
				return fmt.Errorf("packages: %s cannot be read", name)
			}
			p, err := CheckFile(name, data)
			if err != nil {
				return fmt.Errorf("packages: %w", err)
			}
			p.Source = source
			if i := s.index(p.Kind, p.Package); i >= 0 {
				if s.list[i].Source != SourceFramework || p.Kind != KindPolicy {
					return fmt.Errorf("packages: %s: a %s package named %s is already served", name, p.Kind, p.Package)
				}
				s.list[i] = p
				continue
			}
			s.list = append(s.list, p)
		}
	}
	return nil
}

// index is where the package of kind named name is in s, or -1.
func (s *Set) index(kind, name string) int {
	for i, p := range s.list {
		if p.Kind == kind && p.Package == name {
			return i
		}
	}
	return -1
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

package wall

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Turns that start together make their folders beside each other's. One made
// between the list of what a turn's wall hides and the check of it is on no
// list, so the check refused the wall and the turn ended failed (2026-12-16).
// The wall is built again and hides the new folder too. It is refused when
// new folders never stop coming, and at once for anything but a folder.
func TestAFolderMadeWhileAWallIsBuiltIsHidden(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "copies/ws_a", "copies/.caches/ws_a", "walls")
	copies := filepath.Join(root, "copies")
	s := Spec{Level: Copy, Dir: filepath.Join(copies, "ws_a"), Keep: []string{filepath.Join(copies, ".caches/ws_a")}, Own: []string{copies}}
	folder := func(p string) error { return os.Mkdir(p, 0o700) }
	link := func(p string) error { return os.Symlink(root, p) }
	for _, c := range []struct {
		name   string
		make   func(path string) error
		made   int // how many builds something new is made in
		builds int
		want   error
	}{
		{"one", folder, 1, 2, nil},
		{"three", folder, 3, 4, nil},
		{"always", folder, 1 << 30, 100, ErrUnprotected},
		{"link", link, 1, 1, ErrUnprotected},
	} {
		var made []string
		// A build asks for the machine's writes twice: for its list, then for
		// the check, before that walks the folders.
		asked := 0
		machineWrites = func() []Rooted {
			if asked++; asked%2 == 0 && len(made) < c.made {
				p := filepath.Join(copies, fmt.Sprintf(".caches/ws_%s%d", c.name, asked/2))
				if err := c.make(p); err != nil {
					t.Fatal(err)
				}
				made = append(made, p)
			}
			return nil
		}
		args, _, err := Wall{Node: "node", Lib: "lib"}.Command(filepath.Join(root, "walls", c.name), s, []string{"sh"})
		if !errors.Is(err, c.want) || asked != 2*c.builds {
			t.Fatalf("%s: %v after %d builds, want %v after %d", c.name, err, asked/2, c.want, c.builds)
		}
		if c.want != nil {
			continue
		}
		b, err := os.ReadFile(args[3])
		if err != nil {
			t.Fatal(err)
		}
		var set struct {
			Filesystem struct{ DenyRead []string }
		}
		if err := json.Unmarshal(b, &set); err != nil {
			t.Fatal(err)
		}
		for _, p := range made {
			if !slices.Contains(set.Filesystem.DenyRead, p) {
				t.Errorf("%s: the wall started with %s readable: it hides %q", c.name, p, set.Filesystem.DenyRead)
			}
		}
	}
}

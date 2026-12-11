package wall

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// rootedIn is each of paths below home as the wall takes it (Spec.State).
// One not below home is left out, as harness.State never names one.
func rootedIn(home string, paths []string) []Rooted {
	var out []Rooted
	for _, p := range paths {
		if rel, err := filepath.Rel(home, p); err == nil && filepath.IsLocal(rel) {
			out = append(out, Rooted{Root: home, Rel: rel})
		}
	}
	return out
}

// noMachine leaves the machine's own writes out (machineWrites) for the
// test, so the settings it builds name only what it gave.
func noMachine(t *testing.T) {
	t.Helper()
	was := machineWrites
	machineWrites = func() []Rooted { return nil }
	t.Cleanup(func() { machineWrites = was })
}

// settingsOf is a Copy wall's settings with these allowed writes, srt's own
// writes refused and every read hidden, in the exact shape the builder makes
// (exact), as srt gets them: what a test of the write rule hands Check, so a
// refusal is that rule's, not the shape's or the read walk's.
func settingsOf(t *testing.T, allow ...string) []byte {
	t.Helper()
	return settingsIn(t, "", allow...)
}

// settingsIn is settingsOf for a wall whose Node.js reads home as HOME: srt's
// own writes in it are refused too.
func settingsIn(t *testing.T, home string, allow ...string) []byte {
	t.Helper()
	return shaped(t, func(m map[string]any) {
		m["filesystem"].(map[string]any)["allowWrite"] = allow
		m["filesystem"].(map[string]any)["denyWrite"] = srtOwnWrites(home)
		m["filesystem"].(map[string]any)["denyRead"] = []string{"/"}
	})
}

// shaped is the builder's settings for a wall that writes /nowhere/copy
// alone, changed by edit: settings another builder could make.
func shaped(t *testing.T, edit func(map[string]any)) []byte {
	t.Helper()
	noMachine(t)
	m, err := Spec{Dir: "/nowhere/copy"}.Settings()
	if err != nil {
		t.Fatal(err)
	}
	edit(m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mkdirs(t *testing.T, root string, rel ...string) {
	t.Helper()
	for _, r := range rel {
		if err := os.MkdirAll(filepath.Join(root, r), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// protectedOf is what Command checks s's settings against.
func protectedOf(s Spec) Protected {
	return Protected{Ours: s.Own, Data: s.Data, Turn: append([]string{s.Dir}, s.Keep...), Read: s.Read, State: s.State, Home: s.Home}
}

// built is s's settings as srt gets them.
func built(t *testing.T, s Spec) []byte {
	t.Helper()
	set, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// What the spec builds passes the check: a copy with its temp, cache and
// session home beside it, each CLI's state in the person's home (a pattern
// too, on macOS), the machine's own write.
func TestCheckPassesWhatSpecBuilds(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "data/blobs", "data-copies/ws_a", "data-copies/.caches/ws_a", "data-copies/.temps/ws_a/s_a", "data-copies/.homes/s_a", "data-copies/ws_b", "home/.claude/projects", "home/.codex", "cache/mds")
	data, copies, home := filepath.Join(root, "data"), filepath.Join(root, "data-copies"), filepath.Join(root, "home")
	machineWrites = func() []Rooted { return []Rooted{{Root: filepath.Join(root, "cache"), Rel: "mds/mds.lock"}} }
	patternsWere := writePatterns
	t.Cleanup(func() { writePatterns = patternsWere })
	state := []string{filepath.Join(home, ".claude/projects"), filepath.Join(home, ".local/state/claude"), filepath.Join(home, ".codex/state_*.sqlite*")}
	for _, patterns := range []bool{true, false} {
		writePatterns = patterns
		for _, s := range []Spec{
			{Dir: filepath.Join(copies, "ws_a"), Keep: []string{filepath.Join(copies, ".temps/ws_a/s_a"), filepath.Join(copies, ".caches/ws_a")}, State: rootedIn(home, state), Home: home, Own: []string{copies}, Data: data},
			{Dir: filepath.Join(copies, "ws_a"), Keep: []string{filepath.Join(copies, ".temps/ws_a/s_a"), filepath.Join(copies, ".homes/s_a")}, State: rootedIn(home, state), Home: filepath.Join(copies, ".homes/s_a"), Own: []string{copies}, Data: data},
		} {
			if err := Check(built(t, s), protectedOf(s)); err != nil {
				t.Fatalf("patterns %v: the settings built for %v were refused: %v", patterns, s.Keep, err)
			}
		}
	}
}

// The allow-list is all a turn writes: its copy, its own folders, each
// CLI's state and the machine's own. Nothing else is on it: not "/", not
// the home, not the shared temp folder.
func TestSettingsWriteOnlyTheTurnsOwn(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "copies/ws_a", "copies/.temps/ws_a/s_a", "home")
	home := filepath.Join(root, "home")
	s := Spec{Dir: filepath.Join(root, "copies/ws_a"), Keep: []string{filepath.Join(root, "copies/.temps/ws_a/s_a")}, State: rootedIn(home, []string{filepath.Join(home, ".claude/todos")}), Home: home}
	set, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	fs := set["filesystem"].(map[string]any)
	want := []string{s.Dir, s.Keep[0], filepath.Join(home, ".claude/todos")}
	if got := fs["allowWrite"].([]string); !slices.Equal(got, want) {
		t.Errorf("allowWrite %q, want %q", got, want)
	}
	refused := fs["denyWrite"].([]string)
	for _, p := range []string{"/tmp/claude", "/private/tmp/claude", filepath.Join(home, ".npm/_logs"), filepath.Join(home, ".claude/debug")} {
		if !slices.Contains(refused, p) {
			t.Errorf("denyWrite %q: srt's own %s is not refused", refused, p)
		}
	}
}

// A turn folder that is the data folder, or holds it or the copies folder,
// refuses the wall: the turn would write all of it (found in review
// 2026-11-28, a home that was the data folder).
func TestCheckRefusesATurnFolderAboveAgentBusFolders(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "home/events", "home-copies/ws_a", "home-copies/ws_b")
	home, copies, copy := filepath.Join(root, "home"), filepath.Join(root, "home-copies"), filepath.Join(root, "home-copies/ws_a")
	w := Wall{Node: "node", Lib: "lib"}
	for i, s := range []Spec{
		{Level: Copy, Dir: copy, Keep: []string{home}, Own: []string{home, copies}},
		{Level: Copy, Dir: copy, Keep: []string{root}, Own: []string{copies}},
		{Level: Copy, Dir: copy, Keep: []string{root}, Data: home},
	} {
		if _, _, err := w.Command(filepath.Join(root, fmt.Sprint("w", i)), s, []string{"sh"}); err == nil {
			t.Errorf("case %d, Keep %v: the wall was built", i, s.Keep)
		}
	}
}

// The person's home is never a turn's own folder: Keep the real home (or a
// folder above it) refuses the wall; a session's home in the copies folder
// that is the turn's HOME passes.
func TestCheckRefusesThePersonsHome(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "Users/me/Sites/project", "copies/ws_a", "copies/.homes/s_a")
	me, copies := filepath.Join(root, "Users/me"), filepath.Join(root, "copies")
	copy, sessionHome := filepath.Join(copies, "ws_a"), filepath.Join(copies, ".homes/s_a")
	for _, keep := range []string{me, filepath.Join(root, "Users")} {
		s := Spec{Dir: copy, Keep: []string{keep}, Home: me, Own: []string{copies}}
		if err := Check(built(t, s), protectedOf(s)); !errors.Is(err, ErrUnprotected) {
			t.Errorf("Keep %s with HOME %s: %v, want refused", keep, me, err)
		}
	}
	s := Spec{Dir: copy, Keep: []string{sessionHome}, Home: sessionHome, Own: []string{copies}}
	if err := Check(built(t, s), protectedOf(s)); err != nil {
		t.Errorf("a session's own home: %v", err)
	}
}

// A protected folder reached through a link is checked by its real path: a
// turn folder that is a link into the wall's own files is refused.
func TestCheckFollowsAProtectedLink(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "real", "copy")
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(root, "real"), link); err != nil {
		t.Fatal(err)
	}
	s := Spec{Dir: filepath.Join(root, "copy"), Keep: []string{link}}
	p := protectedOf(s)
	p.Whole = []string{filepath.Join(root, "real")}
	if err := Check(built(t, s), p); !errors.Is(err, ErrUnprotected) {
		t.Fatalf("a kept folder that is a link into a whole folder: %v, want refused", err)
	}
	p.Whole = []string{filepath.Join(root, "elsewhere")}
	if err := Check(built(t, s), p); err != nil {
		t.Fatalf("the same link, nothing protected there: %v", err)
	}
}

// Each mistake a builder could make in the allow-list, as settings: the
// check refuses every one, whatever built it.
func TestCheckRefusesEachWrongAllowList(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	data, copies, home := filepath.Join(root, "data"), filepath.Join(root, "copies"), filepath.Join(root, "home")
	mkdirs(t, root, "data/blobs", "copies/ws_a", "copies/ws_b", "copies/.caches/ws_a", "home/.claude/projects", "home/Sites/project", "walls/w1")
	copy, cache := filepath.Join(copies, "ws_a"), filepath.Join(copies, ".caches/ws_a")
	state := []string{filepath.Join(home, ".claude/projects")}
	p := Protected{Whole: []string{filepath.Join(root, "walls/w1")}, Ours: []string{copies}, Data: data, Turn: []string{copy, cache}, State: rootedIn(home, state), Home: home}
	for name, allow := range map[string][]string{
		"the whole disk":            {"/", copy, cache},
		"the home":                  {home, copy, cache},
		"a project in the home":     {filepath.Join(home, "Sites/project"), copy, cache},
		"another copy":              {filepath.Join(copies, "ws_b"), copy, cache},
		"the copies folder":         {copies, copy, cache},
		"the data folder":           {data, copy, cache},
		"a folder in the data":      {filepath.Join(data, "blobs"), copy, cache},
		"the wall's own files":      {filepath.Join(root, "walls/w1"), copy, cache},
		"the shared temp folder":    {"/private/tmp", copy, cache},
		"a CLI's whole folder":      {filepath.Join(home, ".claude"), copy, cache},
		"a state path not the CLIs": {filepath.Join(home, ".claude/settings.json"), copy, cache},
	} {
		if err := Check(settingsIn(t, home, allow...), p); !errors.Is(err, ErrUnprotected) {
			t.Errorf("%s allowed: %v, want refused", name, err)
		}
	}
	if err := Check(settingsIn(t, home, copy, cache, state[0]), p); err != nil {
		t.Fatalf("the rule's own list: %v", err)
	}
	// srt's own writes left open.
	open := shaped(t, func(m map[string]any) {
		m["filesystem"].(map[string]any)["allowWrite"] = []string{copy, cache}
		m["filesystem"].(map[string]any)["denyWrite"] = srtOwnWrites(home)[1:]
		m["filesystem"].(map[string]any)["denyRead"] = []string{"/"}
	})
	if err := Check(open, p); !errors.Is(err, ErrUnprotected) {
		t.Errorf("srt's /tmp/claude left writable: %v, want refused", err)
	}
	if err := Check(settingsOf(t, copy, cache), p); !errors.Is(err, ErrUnprotected) {
		t.Errorf("srt's ~/.npm/_logs left writable: %v, want refused", err)
	}
	// The session's cache replaced with a link to the store: the store looks
	// like the turn's own, and is refused.
	if err := os.RemoveAll(cache); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(data, "blobs"), cache); err != nil {
		t.Fatal(err)
	}
	s := Spec{Dir: copy, Keep: []string{cache}, Own: []string{copies}, Data: data}
	if _, _, err := (Wall{Node: "node", Lib: "lib"}).Command(filepath.Join(root, "w2"), s, []string{"sh"}); err == nil {
		t.Errorf("a linked cache: the wall was built")
	}
}

// The settings are the exact shape the builder makes, or the wall is not
// started. Each case is settings another builder could make, which a check
// reading the write lists its own way accepted while srt read them
// otherwise (found in review 2026-11-28, t_5126b3e984148cd2).
func TestCheckAcceptsOnlyTheBuildersShape(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "app/src", "copy")
	app, copy := filepath.Join(root, "app"), filepath.Join(root, "copy")
	p := Protected{Whole: []string{app}, Turn: []string{copy}}
	fs := func(m map[string]any) map[string]any { return m["filesystem"].(map[string]any) }
	if err := Check(settingsOf(t, copy), p); err != nil {
		t.Fatalf("the builder's own shape: %v", err)
	}
	cases := []struct {
		name string
		edit func(map[string]any)
	}{
		// Finding 1: srt drops every filesystem rule.
		{"filesystem.disabled true", func(m map[string]any) { fs(m)["allowWrite"] = []string{copy}; fs(m)["disabled"] = true }},
		{"filesystem.disabled false", func(m map[string]any) { fs(m)["allowWrite"] = []string{copy}; fs(m)["disabled"] = false }},
		{"no allowWrite at all", func(m map[string]any) { delete(fs(m), "allowWrite") }},
		{"an empty allowWrite", func(m map[string]any) { fs(m)["allowWrite"] = []string{} }},
		// Other fields srt reads, and one it does not.
		{"allowGitConfig", func(m map[string]any) { fs(m)["allowWrite"] = []string{copy}; fs(m)["allowGitConfig"] = true }},
		{"a key srt does not know", func(m map[string]any) { fs(m)["allowWrite"] = []string{copy}; m["extra"] = 1 }},
		{"a key in another case", func(m map[string]any) {
			fs(m)["AllowWrite"] = []string{copy}
			delete(fs(m), "allowWrite")
		}},
		{"enableWeakerNestedSandbox", func(m map[string]any) { fs(m)["allowWrite"] = []string{copy}; m["enableWeakerNestedSandbox"] = true }},
		{"an allowedDomains list", func(m map[string]any) {
			fs(m)["allowWrite"] = []string{copy}
			m["network"].(map[string]any)["allowedDomains"] = []string{}
		}},
		// srt's {path, literal} entry, and spellings srt rewrites.
		{"a literal entry", func(m map[string]any) { fs(m)["allowWrite"] = []any{map[string]any{"path": copy, "literal": true}} }},
		{"a trailing slash", func(m map[string]any) { fs(m)["allowWrite"] = []string{copy + "/"} }},
		{"a home spelling", func(m map[string]any) { fs(m)["allowWrite"] = []string{copy, "~/x"} }},
		{"a relative path", func(m map[string]any) { fs(m)["allowWrite"] = []string{copy, "x"} }},
		{"a path with ..", func(m map[string]any) { fs(m)["allowWrite"] = []string{app + "/../copy"} }},
		{"a deny that is a home spelling", func(m map[string]any) { fs(m)["allowWrite"] = []string{copy}; fs(m)["denyWrite"] = []string{"~/x"} }},
	}
	for _, c := range cases {
		if err := Check(shaped(t, c.edit), p); err == nil {
			t.Errorf("%s: accepted, want refused", c.name)
		}
	}
}

// Finding 3: a path srt reads as a pattern never reaches it, but the one
// pattern a wall writes: a last part with "*" below a plain folder, in
// allowWrite, where srt reads one (macOS). A folder named with brackets is
// read as a character class on macOS, or dropped while it is not there on
// Linux. The wall is refused in fixed words naming no path.
func TestCheckRefusesAPathSrtReadsAsAPattern(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "copy", "home")
	copy, home := filepath.Join(root, "copy"), filepath.Join(root, "home")
	for i, name := range []string{"project-[abc]", "a*b", "what?", "x]"} {
		p := filepath.Join(root, name)
		_, _, err := Wall{Node: "node", Lib: "lib"}.Command(filepath.Join(root, fmt.Sprintf("wall-%d", i)),
			Spec{Level: Copy, Dir: copy, Keep: []string{p}}, []string{"sh"})
		if !errors.Is(err, ErrPattern) {
			t.Errorf("%s kept: %v, want the wall refused for a pattern", name, err)
		}
		if err != nil && strings.Contains(err.Error(), root) {
			t.Errorf("%s: the refusal %q names a path", name, err)
		}
		hidden := shaped(t, func(m map[string]any) { m["filesystem"].(map[string]any)["denyRead"] = []string{p} })
		if err := Check(hidden, Protected{Turn: []string{"/nowhere/copy"}}); !errors.Is(err, ErrPattern) {
			t.Errorf("%s hidden: %v, want refused for a pattern", name, err)
		}
	}
	was := writePatterns
	t.Cleanup(func() { writePatterns = was })
	writePatterns = true
	for _, bad := range []string{"*", "**", "state_?.sqlite", "state_[0-9].sqlite"} {
		s := Spec{Level: Copy, Dir: copy, State: rootedIn(home, []string{filepath.Join(home, ".codex", bad)})}
		if _, _, err := (Wall{Node: "node", Lib: "lib"}).Command(filepath.Join(root, "w-"+strings.ReplaceAll(bad, "*", "s")), s, []string{"sh"}); !errors.Is(err, ErrPattern) {
			t.Errorf("state pattern %q: %v, want refused for a pattern", bad, err)
		}
	}
	good := Spec{Level: Copy, Dir: copy, State: rootedIn(home, []string{filepath.Join(home, ".codex/state_*.sqlite*")})}
	if err := Check(built(t, good), protectedOf(good)); err != nil {
		t.Errorf("Codex's state pattern on macOS: %v", err)
	}
	// Where srt drops a pattern (Linux), none is accepted.
	b := built(t, good)
	writePatterns = false
	if err := Check(b, protectedOf(good)); !errors.Is(err, ErrPattern) {
		t.Errorf("a pattern where srt drops it: %v, want refused", err)
	}
}

// On Linux a state pattern is put in as the names it matches on disk when
// the wall is built: plain paths srt binds.
func TestStatePatternOffMacOSIsTheNamesThere(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "home/.codex", "copy")
	for _, f := range []string{"state_5.sqlite", "state_5.sqlite-wal", "config.toml"} {
		if err := os.WriteFile(filepath.Join(root, "home/.codex", f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	was := writePatterns
	t.Cleanup(func() { writePatterns = was })
	writePatterns = false
	s := Spec{Dir: filepath.Join(root, "copy"), State: rootedIn(filepath.Join(root, "home"), []string{filepath.Join(root, "home/.codex/state_*.sqlite*")})}
	w, err := s.Writable()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{s.Dir, filepath.Join(root, "home/.codex/state_5.sqlite"), filepath.Join(root, "home/.codex/state_5.sqlite-wal")}
	if !slices.Equal(w, want) {
		t.Errorf("Writable %q, want %q", w, want)
	}
	if err := Check(built(t, s), protectedOf(s)); err != nil {
		t.Errorf("the names on disk: %v", err)
	}
}

// A pattern entry covers the names in its folder it matches, and what is
// below them, and nothing else (covered).
func TestCoveredReadsAPatternAsSrtDoes(t *testing.T) {
	allow := []string{"/h/.codex/state_*.sqlite*", "/c/copy"}
	for p, want := range map[string]bool{
		"/h/.codex/state_5.sqlite":     true,
		"/h/.codex/state_5.sqlite-wal": true,
		"/h/.codex/state_5.sqlite/x":   true,
		"/h/.codex/config.toml":        false,
		"/h/.codex":                    false,
		"/h/.codex/sub/state_5.sqlite": false,
		"/c/copy":                      true,
		"/c/copy/a/b":                  true,
		"/c/copyx":                     false,
	} {
		if got := covered(p, allow); got != want {
			t.Errorf("covered(%s) = %v, want %v", p, got, want)
		}
	}
}

// Reads are checked from the bytes srt gets: what the builder makes passes,
// and settings that leave the data folder readable or writable, or anything
// of the copies folder readable but the turn's folders and Read, are
// refused, whoever built them (found 2026-11-30: a Copy turn read the
// owner's token). Hiding each entry of the data folder is not enough: a file
// made there later, such as open.html, would be readable (found in review
// 2026-11-30). Read opens reads only.
func TestCheckRefusesAReadableSecret(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "data/subscriptions", "copies/.bin", "copies/.homes/s_a", "copies/ws_a")
	data, copies := filepath.Join(root, "data"), filepath.Join(root, "copies")
	for _, f := range []string{"token", "subscriptions/claude.json"} {
		if err := os.WriteFile(filepath.Join(data, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bin, copyDir, home := filepath.Join(copies, ".bin"), filepath.Join(copies, "ws_a"), filepath.Join(copies, ".homes/s_a")
	if err := os.Symlink(copies, filepath.Join(root, "copies-link")); err != nil {
		t.Fatal(err)
	}
	s := Spec{Dir: copyDir, Keep: []string{home}, Own: []string{copies}, Data: data, Read: []string{bin}}
	set, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	p := protectedOf(s)
	if err := Check(b, p); err != nil {
		t.Fatalf("the settings built were refused: %v", err)
	}
	edited := func(list string, edit func([]string) []string) []byte {
		fs := set["filesystem"].(map[string]any)
		was := fs[list].([]string)
		fs[list] = edit(slices.Clone(was))
		defer func() { fs[list] = was }()
		b, err := json.Marshal(set)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	without := func(list, x string) []byte {
		return edited(list, func(l []string) []string { return slices.DeleteFunc(l, func(q string) bool { return q == x }) })
	}
	with := func(list, x string) []byte {
		return edited(list, func(l []string) []string { return append(l, x) })
	}
	entries := edited("denyRead", func(l []string) []string {
		l = slices.DeleteFunc(l, func(q string) bool { return q == data })
		return append(l, filepath.Join(data, "token"), filepath.Join(data, "subscriptions"))
	})
	for name, c := range map[string]struct {
		settings []byte
		read     []string
	}{
		"the data folder readable":              {without("denyRead", data), s.Read},
		"the data folder written":               {with("allowWrite", data), s.Read},
		"only the data folder's entries hidden": {entries, s.Read},
		"the API client's folder written":       {with("allowWrite", bin), s.Read},
		"a readable folder not named":           {b, nil},
		"a read folder through a link":          {b, []string{filepath.Join(root, "copies-link", ".bin")}},
	} {
		q := p
		q.Read = c.read
		if err := Check(c.settings, q); !errors.Is(err, ErrUnprotected) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
}

// A path is resolved from its deepest folder that is there, however many
// parts are missing: a folder two levels below a link (as /tmp/a/b is on
// macOS, where /tmp is a link) is allowed by the path the kernel makes it at
// (found in review 2026-11-29, t_e8a630f24993fbbf).
func TestResolvedFromTheDeepestFolderThere(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "real", "copy")
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(root, "real"), link); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "real/parent/state")
	missing := filepath.Join(link, "parent/state")
	if got := resolved(missing); got != want {
		t.Fatalf("resolved(%s) = %s, want %s", missing, got, want)
	}
	if got := resolved(filepath.Join(link, "a/b/c/d")); got != filepath.Join(root, "real/a/b/c/d") {
		t.Errorf("four missing parts: %s", got)
	}
	set, err := Spec{Dir: filepath.Join(root, "copy"), State: rootedIn(link, []string{missing})}.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if allow := set["filesystem"].(map[string]any)["allowWrite"].([]string); !slices.Contains(allow, want) {
		t.Errorf("the settings allow %q, want the real path %s", allow, want)
	}
}

// The check accepts two shapes and no other: every Unix socket open, and
// that one key left out (a runner where the open shape lets a command make a
// user namespace, Spec.NoSockets). A wall asked for one shape is never
// started with the other, and the key with any other value is refused.
func TestCheckAcceptsTheTwoShapesOnly(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	copy := filepath.Join(root, "copy")
	mkdirs(t, root, "copy")
	for _, noSockets := range []bool{false, true} {
		s := Spec{Level: Copy, Dir: copy, NoSockets: noSockets}
		b := built(t, s)
		if got := strings.Contains(string(b), "allowAllUnixSockets"); got == noSockets {
			t.Fatalf("NoSockets %v: settings %s", noSockets, b)
		}
		if err := Check(b, protectedOf(s)); err != nil {
			t.Errorf("NoSockets %v: the builder's own settings refused: %v", noSockets, err)
		}
		if _, _, _, sockets, _, err := exact(b); err != nil || sockets == noSockets {
			t.Errorf("NoSockets %v: read as sockets %v, %v", noSockets, sockets, err)
		}
		if _, _, err := (Wall{Node: "node", Lib: "index.js"}).Command(filepath.Join(root, fmt.Sprint("wall-", noSockets)), s, []string{"true"}); err != nil {
			t.Errorf("NoSockets %v: Command: %v", noSockets, err)
		}
	}
	open := string(settingsOf(t, copy))
	for name, bad := range map[string]string{
		"sockets set false": strings.Replace(open, `"allowAllUnixSockets":true`, `"allowAllUnixSockets":false`, 1),
		"a list of sockets": strings.Replace(open, `"allowAllUnixSockets":true`, `"allowUnixSockets":["/var/run/docker.sock"]`, 1),
		"local binding out": strings.Replace(open, `"allowLocalBinding":true,`, ``, 1),
	} {
		if bad == open {
			t.Fatalf("%s: the case changed nothing", name)
		}
		if err := Check([]byte(bad), Protected{Turn: []string{copy}}); !errors.Is(err, ErrUnprotected) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
}

// On Linux srt's own tools are named by plain paths outside the copy and
// every folder of AgentBus's, and the shape holds them or is refused: srt
// looks up whichever is not named on PATH, in the copy, and runs it before
// the wall is there (found in review 2026-11-29, t_d30bb016c76d34ec).
func TestCheckNamesSrtsToolsOutsideTheCopy(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "data", "copies/ws_a", "bin", "copies/ws_a/bin")
	data, copyDir, bin := filepath.Join(root, "data"), filepath.Join(root, "copies/ws_a"), filepath.Join(root, "bin")
	ours := []string{data, filepath.Join(root, "copies")}
	tools := func(bwrap, socat, rg string) *Tools { return &Tools{Bwrap: bwrap, Socat: socat, Rg: rg} }
	good := tools(bin+"/bwrap", bin+"/socat", bin+"/rg")
	build := func(tl *Tools) []byte {
		t.Helper()
		return built(t, Spec{Dir: copyDir, Own: ours, Tools: tl})
	}
	check := func(b []byte) error { return Check(b, Protected{Ours: ours, Turn: []string{copyDir}}) }
	withTools(t)
	if err := check(build(good)); err != nil {
		t.Fatalf("tools outside the copy: %v", err)
	}
	link := filepath.Join(bin, "into-copy")
	if err := os.Symlink(filepath.Join(copyDir, "bin"), link); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{
		"no tools named":        build(nil),
		"bwrap in the copy":     build(tools(copyDir+"/bwrap", bin+"/socat", bin+"/rg")),
		"socat in the copy":     build(tools(bin+"/bwrap", copyDir+"/bin/socat", bin+"/rg")),
		"rg in the data folder": build(tools(bin+"/bwrap", bin+"/socat", data+"/rg")),
		"bwrap in another copy": build(tools(root+"/copies/ws_b/bwrap", bin+"/socat", bin+"/rg")),
		"bwrap through a link":  build(tools(link+"/bwrap", bin+"/socat", bin+"/rg")),
		"a relative bwrap":      build(tools("bwrap", bin+"/socat", bin+"/rg")),
		"a dot bwrap":           build(tools("./bwrap", bin+"/socat", bin+"/rg")),
		"ripgrep with more fields": shaped(t, func(m map[string]any) {
			m["bwrapPath"], m["socatPath"] = bin+"/bwrap", bin+"/socat"
			m["ripgrep"] = map[string]any{"command": bin + "/rg", "args": []string{"-u"}}
		}),
		"bwrapPath not a string": shaped(t, func(m map[string]any) {
			m["bwrapPath"], m["socatPath"] = 1, bin+"/socat"
			m["ripgrep"] = map[string]any{"command": bin + "/rg"}
		}),
	} {
		if err := check(b); !errors.Is(err, ErrUnprotected) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
	// Off Linux the shape names no tool.
	linuxTools = false
	if err := check(build(good)); !errors.Is(err, ErrUnprotected) {
		t.Errorf("tools named off Linux: %v, want refused", err)
	}
	if err := check(build(nil)); err != nil {
		t.Errorf("no tools off Linux: %v", err)
	}
}

// A state path with a link below the person's home is left off the list,
// wherever the link points: resolved, a ~/.claude/projects linked to a
// project put the project on it, and the check passed it (found in review
// 2026-12-07, t_7a79a9ab7008917f). So is a Codex .tmp name or the Keychain
// lock a turn replaced with a link, and a link on the way to either. The
// home itself may be a link: that is the person's own.
func TestStateLinksAreNotFollowed(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "real-home/.claude", "real-home/.codex", "real-home/Sites/project", "copy", "cache/mds", "elsewhere")
	if err := os.Symlink(filepath.Join(root, "real-home"), filepath.Join(root, "home")); err != nil {
		t.Fatal(err)
	}
	home, project := filepath.Join(root, "home"), filepath.Join(root, "real-home/Sites/project")
	for _, l := range [][2]string{
		{project, "real-home/.claude/projects"},
		{project, "real-home/.codex/state_5.sqlite"},
		{filepath.Join(project, "x"), "cache/mds/mds.lock"},
		{filepath.Join(root, "elsewhere"), "real-home/.local"},
	} {
		if err := os.Symlink(l[0], filepath.Join(root, l[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "real-home/.codex/state_6.sqlite"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	machineWrites = func() []Rooted { return []Rooted{{Root: filepath.Join(root, "cache"), Rel: "mds/mds.lock"}} }
	was := writePatterns
	t.Cleanup(func() { writePatterns = was })
	state := []string{filepath.Join(home, ".claude/projects"), filepath.Join(home, ".local/state/claude"),
		filepath.Join(home, ".codex/state_*.sqlite*"), filepath.Join(root, "real-home/.claude/todos")}
	for _, patterns := range []bool{true, false} {
		writePatterns = patterns
		s := Spec{Level: Copy, Dir: filepath.Join(root, "copy"), State: rootedIn(home, state), Home: home}
		w, err := s.Writable()
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range w {
			if strings.HasPrefix(a, project) || strings.HasPrefix(a, filepath.Join(root, "elsewhere")) ||
				a == filepath.Join(root, "real-home/.claude/projects") || a == filepath.Join(root, "cache/mds/mds.lock") {
				t.Errorf("patterns %v: a link is on the allow-list: %s", patterns, a)
			}
		}
		if !patterns && !slices.Contains(w, filepath.Join(root, "real-home/.codex/state_6.sqlite")) {
			t.Errorf("a plain state file is not on the list: %q", w)
		}
		// The check refuses the list a builder that followed the link
		// would make.
		set, err := s.Settings()
		if err != nil {
			t.Fatal(err)
		}
		fsys := set["filesystem"].(map[string]any)
		fsys["allowWrite"] = append(fsys["allowWrite"].([]string), project)
		b, err := json.Marshal(set)
		if err != nil {
			t.Fatal(err)
		}
		if err := Check(b, protectedOf(s)); !errors.Is(err, ErrUnprotected) {
			t.Errorf("patterns %v: a followed link passed the check: %v", patterns, err)
		}
	}
}

// The registry's own state list, as the runner hands it to the wall, with a
// CLI's config folder (~/.claude, ~/.codex, ~/.local) itself a link to a
// project: nothing in the project is writable, and the check refuses a
// list that named it (found in review 2026-12-07, t_e1c5c78e933fcc0e).
func TestRegistryStateThroughALinkedConfigFolder(t *testing.T) {
	noMachine(t)
	for _, linked := range []string{".claude", ".codex", ".local"} {
		root := realTemp(t)
		mkdirs(t, root, "home", "copy", "project/projects", "project/share/opencode")
		home, project := filepath.Join(root, "home"), filepath.Join(root, "project")
		if err := os.Symlink(project, filepath.Join(home, linked)); err != nil {
			t.Fatal(err)
		}
		var state []Rooted
		for _, p := range harness.State([]string{"HOME=" + home}) {
			state = append(state, Rooted{Root: p.Root, Rel: p.Rel})
		}
		s := Spec{Level: Copy, Dir: filepath.Join(root, "copy"), State: state, Home: home}
		w, err := s.Writable()
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range w {
			if strings.HasPrefix(a, project) || strings.HasPrefix(a, filepath.Join(home, linked)) {
				t.Errorf("%s a link: %s is on the allow-list", linked, a)
			}
		}
		set, err := s.Settings()
		if err != nil {
			t.Fatal(err)
		}
		fsys := set["filesystem"].(map[string]any)
		fsys["allowWrite"] = append(fsys["allowWrite"].([]string), filepath.Join(project, "projects"))
		b, err := json.Marshal(set)
		if err != nil {
			t.Fatal(err)
		}
		if err := Check(b, protectedOf(s)); err == nil {
			t.Errorf("%s a link: the check let the project be written", linked)
		}
	}
}

// Where srt binds only what is there (Linux), Command makes each missing
// plain state name of the turn's own CLI first, as its kind, so the CLI can
// write it: codex failed at start without installation_id and
// thread-writer-locks (#325). It makes no other CLI's state, no pattern, nothing in a folder that is not there or is a link,
// never through a link, and leaves what is there as it is. On macOS, where
// the CLI makes the name itself, nothing is made.
func TestCommandMakesMissingStateWhereSrtBindsOnlyWhatIsThere(t *testing.T) {
	noMachine(t)
	root := realTemp(t)
	mkdirs(t, root, "home/.codex", "home/.claude/debug", "copy", "elsewhere")
	home := filepath.Join(root, "home")
	if err := os.Symlink(filepath.Join(root, "elsewhere"), filepath.Join(home, ".linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "elsewhere", "aimed"), filepath.Join(home, ".codex", "dangling")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "kept"), []byte("id"), 0o600); err != nil {
		t.Fatal(err)
	}
	state := []Rooted{
		{Root: home, Rel: ".codex/installation_id", File: true},
		{Root: home, Rel: ".codex/thread-writer-locks"},
		{Root: home, Rel: ".codex/logs_*.sqlite*", File: true},
		{Root: home, Rel: ".codex/kept", File: true},
		{Root: home, Rel: ".codex/dangling", File: true},
		{Root: home, Rel: ".gone/sessions"},
		{Root: home, Rel: ".linked/sessions"},
	}
	was := bindsOnlyWhatIsThere
	t.Cleanup(func() { bindsOnlyWhatIsThere = was })
	for _, binds := range []bool{false, true} {
		bindsOnlyWhatIsThere = binds
		// Make is the turn's own CLI's: another CLI's state the wall allows
		// is not made, nor a name the wall does not allow (found in review
		// on #328).
		// Nor one srt denies though the list allows it: ~/.claude/debug is
		// srt's own, which the wall refuses (srtOwnWrites).
		other, notAllowed := Rooted{Root: home, Rel: ".codex/other"}, Rooted{Root: home, Rel: ".codex/not-allowed", File: true}
		denied := Rooted{Root: home, Rel: ".claude/debug/made", File: true}
		s := Spec{Level: Copy, Dir: filepath.Join(root, "copy"), Home: home, State: append(slices.Clone(state), other, denied), Make: append(slices.Clone(state), notAllowed, denied)}
		if _, _, err := (Wall{Node: "node", Lib: "lib"}).Command(filepath.Join(root, fmt.Sprint("w-", binds)), s, []string{"sh"}); err != nil {
			t.Fatal(err)
		}
		_, err := os.Lstat(filepath.Join(home, ".codex", "installation_id"))
		if made := err == nil; made != binds {
			t.Fatalf("bindsOnlyWhatIsThere %v: installation_id made %v", binds, made)
		}
	}
	for rel, dir := range map[string]bool{".codex/installation_id": false, ".codex/thread-writer-locks": true} {
		fi, err := os.Lstat(filepath.Join(home, rel))
		if err != nil || fi.IsDir() != dir || fi.Mode()&fs.ModeSymlink != 0 || (!dir && fi.Size() != 0) {
			t.Errorf("%s: %v %v, want made empty, folder %v", rel, fi, err, dir)
		}
	}
	if b, err := os.ReadFile(filepath.Join(home, ".codex", "kept")); err != nil || string(b) != "id" {
		t.Errorf("kept: %q %v, want left as it was", b, err)
	}
	// A wall that is refused makes nothing: here its state is in AgentBus's
	// data folder, which the wall hides whole (found in review on #328).
	mkdirs(t, root, "data/.codex")
	data := filepath.Join(root, "data")
	inData := []Rooted{{Root: data, Rel: ".codex/installation_id", File: true}}
	refused := Spec{Level: Copy, Dir: filepath.Join(root, "copy"), Data: data, State: inData, Make: inData}
	if _, _, err := (Wall{Node: "node", Lib: "lib"}).Command(filepath.Join(root, "w-refused"), refused, []string{"sh"}); err == nil {
		t.Error("a wall with state in the data folder was built")
	}
	if _, err := os.Lstat(filepath.Join(data, ".codex", "installation_id")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused wall made its state (%v)", err)
	}
	for _, rel := range []string{".codex/logs_*.sqlite*", ".codex/other", ".codex/not-allowed", ".claude/debug/made", ".gone", "elsewhere/aimed", "elsewhere/sessions"} {
		base := home
		if strings.HasPrefix(rel, "elsewhere") {
			base = root
		}
		if _, err := os.Lstat(filepath.Join(base, rel)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s was made (%v)", rel, err)
		}
	}
}

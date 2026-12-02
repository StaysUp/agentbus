package wall

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// settingsOf is a Copy wall's settings with these denied writes, and every
// read hidden, in the exact shape the builder makes (exact), as srt gets
// them: what a test of the write walk hands Check, so a refusal is that
// walk's, not the shape's or the read walk's.
func settingsOf(t *testing.T, deny ...string) []byte {
	t.Helper()
	return shaped(t, func(m map[string]any) {
		if deny == nil {
			deny = []string{}
		}
		m["filesystem"].(map[string]any)["denyWrite"] = deny
		m["filesystem"].(map[string]any)["denyRead"] = []string{"/"}
	})
}

// shaped is the builder's settings for a wall that denies nothing, changed
// by edit: settings another builder could make.
func shaped(t *testing.T, edit func(map[string]any)) []byte {
	t.Helper()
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

// What the spec builds passes the check: a new copy beside the data folder,
// and a copy opened before 0.6.9 inside it.
func TestCheckPassesWhatSpecBuilds(t *testing.T) {
	root := realTemp(t)
	data, copies, mine := filepath.Join(root, "data"), filepath.Join(root, "data-copies"), filepath.Join(root, "mine")
	mkdirs(t, root, "data/sessions/ws_old", "data/sessions/.isolation/ws_old", "data/blobs", "data-copies/ws_a", "data-copies/.caches/ws_a", "data-copies/ws_b", "mine", "home")
	home := filepath.Join(root, "home")
	for _, s := range []Spec{
		{Dir: filepath.Join(copies, "ws_a"), Keep: []string{filepath.Join(copies, ".caches/ws_a"), home}, Deny: []string{mine}, Own: []string{data, copies}},
		{Dir: filepath.Join(data, "sessions/ws_old"), Keep: []string{home}, Deny: []string{mine}, Own: []string{data, copies}},
	} {
		set, err := s.Settings()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(set)
		if err := Check(b, s.Deny, s.Own, s.Data, append([]string{s.Dir}, s.Keep...), nil); err != nil {
			t.Fatalf("the settings built for %s were refused: %v", s.Dir, err)
		}
	}
}

// A home that is the data folder (AGENTBUS_HOME=$HOME): the turn keeps its
// home writable, so the data folder is writable whole, and the wall is not
// started (found in review 2026-11-28). A home above the data folder leaves
// the data folder denied, and passes.
func TestCheckRefusesAHomeThatIsTheDataFolder(t *testing.T) {
	root := realTemp(t)
	mkdirs(t, root, "home/events", "home-copies/ws_a")
	home, copy := filepath.Join(root, "home"), filepath.Join(root, "home-copies/ws_a")
	w := Wall{Node: "node", Lib: "lib"}
	_, _, err := w.Command(filepath.Join(root, "w1"), Spec{Level: Copy, Dir: copy, Keep: []string{home}, Own: []string{home, filepath.Join(root, "home-copies")}}, []string{"sh"})
	if !errors.Is(err, ErrUnprotected) {
		t.Fatalf("a home that is the data folder: %v, want the wall refused", err)
	}
	data := filepath.Join(home, "data")
	mkdirs(t, home, "data")
	if _, _, err := w.Command(filepath.Join(root, "w2"), Spec{Level: Copy, Dir: copy, Keep: []string{home}, Own: []string{data}}, []string{"sh"}); err != nil {
		t.Fatalf("a home above the data folder: %v", err)
	}
}

// A protected folder reached through a link is checked by its real path: a
// deny of the link's own spelling does not cover it, the real path does.
func TestCheckFollowsAProtectedLink(t *testing.T) {
	root := realTemp(t)
	mkdirs(t, root, "real", "copy")
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(root, "real"), link); err != nil {
		t.Fatal(err)
	}
	own := []string{filepath.Join(root, "copy")}
	if err := Check(settingsOf(t, link), []string{link}, nil, "", own, nil); !errors.Is(err, ErrUnprotected) {
		t.Fatalf("a deny of the link's spelling only: %v, want refused", err)
	}
	set, err := Spec{Dir: own[0], Deny: []string{link}}.Settings()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(set)
	if err := Check(b, []string{link}, nil, "", own, nil); err != nil {
		t.Fatalf("the built settings for a linked folder: %v", err)
	}
}

// Each earlier finding, as settings a wrong builder could make: the check
// refuses every one (review 2026-11-28, rounds one to three).
func TestCheckRefusesEachEarlierFinding(t *testing.T) {
	root := realTemp(t)
	data, mine := filepath.Join(root, "data"), filepath.Join(root, "mine")
	mkdirs(t, root, "data/sessions/ws_a", "data/sessions/.caches", "data/blobs", "data/homes/s_a", "mine")
	copy := filepath.Join(data, "sessions/ws_a")
	j := func(r string) string { return filepath.Join(data, r) }
	cases := []struct {
		name      string
		deny      []string
		protected []string
		own       []string
	}{
		{"an entry of the data folder left out", []string{j("sessions/.caches"), mine}, []string{data, mine}, []string{copy}},
		{"a registered folder left out", []string{j("blobs"), j("homes"), j("sessions/.caches")}, []string{data, mine}, []string{copy}},
		{"the home registered as a folder, carved", []string{j("blobs"), j("homes"), j("sessions/.caches")}, []string{data, root}, []string{copy, root}},
		{"the data folder denied nothing", nil, []string{data}, []string{copy}},
		{"a folder that is not there, not denied", []string{j("blobs"), j("homes"), j("sessions/.caches")}, []string{data, filepath.Join(root, "gone")}, []string{copy}},
	}
	for _, c := range cases {
		// The data folder is AgentBus's own; the rest are the person's.
		if err := Check(settingsOf(t, c.deny...), c.protected[1:], c.protected[:1], "", c.own, nil); !errors.Is(err, ErrUnprotected) {
			t.Errorf("%s: %v, want refused", c.name, err)
		}
	}
	// The session's cache replaced with a link to the store: the store looks
	// like the turn's own, and is refused.
	cache := j("sessions/.caches/ws_a")
	if err := os.Symlink(j("blobs"), cache); err != nil {
		t.Fatal(err)
	}
	if err := Check(settingsOf(t, j("homes")), nil, []string{data}, "", []string{copy, cache}, nil); !errors.Is(err, ErrUnprotected) {
		t.Errorf("a linked cache: %v, want refused", err)
	}
	os.Remove(cache)
	// A folder on the way that cannot be listed.
	if os.Getuid() != 0 {
		sessions := j("sessions")
		if err := os.Chmod(sessions, 0o300); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(sessions, 0o700)
		if err := Check(settingsOf(t, j("blobs"), j("homes")), nil, []string{data}, "", []string{copy}, nil); !errors.Is(err, ErrUnprotected) {
			t.Errorf("an unreadable folder on the way: %v, want refused", err)
		}
	}
}

// The settings are the exact shape the builder makes, or the wall is not
// started. Each case is settings another builder could make, which a check
// reading the write lists its own way accepted while srt read them
// otherwise (found in review 2026-11-28, t_5126b3e984148cd2).
func TestCheckAcceptsOnlyTheBuildersShape(t *testing.T) {
	root := realTemp(t)
	mkdirs(t, root, "app/src", "copy")
	app, src, own := filepath.Join(root, "app"), filepath.Join(root, "app/src"), []string{filepath.Join(root, "copy")}
	fs := func(m map[string]any) map[string]any { return m["filesystem"].(map[string]any) }
	if err := Check(settingsOf(t, app), []string{app}, nil, "", own, nil); err != nil {
		t.Fatalf("the builder's own shape: %v", err)
	}
	cases := []struct {
		name string
		edit func(map[string]any)
	}{
		// Finding 1: srt drops every filesystem rule.
		{"filesystem.disabled true", func(m map[string]any) { fs(m)["denyWrite"] = []string{app}; fs(m)["disabled"] = true }},
		{"filesystem.disabled false", func(m map[string]any) { fs(m)["denyWrite"] = []string{app}; fs(m)["disabled"] = false }},
		// Finding 2: only a folder inside the protected one is allowed, and
		// nothing is denied.
		{"allowWrite inside the protected folder", func(m map[string]any) { fs(m)["allowWrite"] = []string{src} }},
		{"allowWrite with more than /", func(m map[string]any) {
			fs(m)["denyWrite"] = []string{app}
			fs(m)["allowWrite"] = []string{"/", src}
		}},
		// Other fields srt reads, and one it does not.
		{"allowGitConfig", func(m map[string]any) { fs(m)["denyWrite"] = []string{app}; fs(m)["allowGitConfig"] = true }},
		{"a key srt does not know", func(m map[string]any) { fs(m)["denyWrite"] = []string{app}; m["extra"] = 1 }},
		{"a key in another case", func(m map[string]any) {
			fs(m)["DenyWrite"] = []string{app}
			delete(fs(m), "denyWrite")
		}},
		{"enableWeakerNestedSandbox", func(m map[string]any) { fs(m)["denyWrite"] = []string{app}; m["enableWeakerNestedSandbox"] = true }},
		{"an allowedDomains list", func(m map[string]any) {
			fs(m)["denyWrite"] = []string{app}
			m["network"].(map[string]any)["allowedDomains"] = []string{}
		}},
		// srt's {path, literal} entry, and spellings srt rewrites.
		{"a literal entry", func(m map[string]any) { fs(m)["denyWrite"] = []any{map[string]any{"path": app, "literal": true}} }},
		{"a trailing slash", func(m map[string]any) { fs(m)["denyWrite"] = []string{app + "/"} }},
		{"a home spelling", func(m map[string]any) { fs(m)["denyWrite"] = []string{app, "~/x"} }},
		{"a relative path", func(m map[string]any) { fs(m)["denyWrite"] = []string{app, "x"} }},
		{"a path with ..", func(m map[string]any) { fs(m)["denyWrite"] = []string{app + "/../app"} }},
	}
	for _, c := range cases {
		if err := Check(shaped(t, c.edit), []string{app}, nil, "", own, nil); !errors.Is(err, ErrUnprotected) {
			t.Errorf("%s: %v, want refused", c.name, err)
		}
	}
}

// Finding 3: a path srt reads as a pattern never reaches it. A registered
// folder named with brackets is denied by a string srt reads as a character
// class (macOS), or drops while the folder is not there (Linux), so it does
// not cover the folder. The wall is refused in fixed words naming no path,
// for a pattern in a protected folder's name, a denied write or a hidden
// read.
func TestCheckRefusesAPathSrtReadsAsAPattern(t *testing.T) {
	root := realTemp(t)
	mkdirs(t, root, "copy", "plain")
	own := []string{filepath.Join(root, "copy")}
	for i, name := range []string{"project-[abc]", "a*b", "what?", "x]"} {
		p := filepath.Join(root, name)
		// As the builder makes them: the folder's own name, denied.
		_, _, err := Wall{Node: "node", Lib: "lib"}.Command(filepath.Join(root, fmt.Sprintf("wall-%d", i)),
			Spec{Level: Copy, Dir: own[0], Deny: []string{p}}, []string{"sh"})
		if !errors.Is(err, ErrPattern) {
			t.Errorf("%s registered: %v, want the wall refused for a pattern", name, err)
		}
		if err != nil && strings.Contains(err.Error(), root) {
			t.Errorf("%s: the refusal %q names a path", name, err)
		}
		if err := Check(settingsOf(t, p), []string{p}, nil, "", own, nil); !errors.Is(err, ErrPattern) {
			t.Errorf("%s denied: %v, want refused for a pattern", name, err)
		}
		hidden := shaped(t, func(m map[string]any) { m["filesystem"].(map[string]any)["denyRead"] = []string{p} })
		if err := Check(hidden, nil, nil, "", own, nil); !errors.Is(err, ErrPattern) {
			t.Errorf("%s hidden: %v, want refused for a pattern", name, err)
		}
	}
}

// Reads are checked as writes are, from the bytes srt gets: what the builder
// makes passes, and settings that leave the data folder readable or writable,
// or anything of the copies folder readable but the turn's folders and Read,
// are refused, whoever built them (found 2026-11-30: a Copy turn read the
// owner's token). Hiding each entry of the data folder is not enough: a file
// made there later, such as open.html, would be readable (found in review
// 2026-11-30). Read opens reads only.
func TestCheckRefusesAReadableSecret(t *testing.T) {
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
	built, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	turn := []string{copyDir, home}
	if err := Check(built, nil, s.Own, s.Data, turn, s.Read); err != nil {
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
	without := func(list, p string) []byte {
		return edited(list, func(l []string) []string { return slices.DeleteFunc(l, func(q string) bool { return q == p }) })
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
		"the data folder written":               {without("denyWrite", data), s.Read},
		"only the data folder's entries hidden": {entries, s.Read},
		"the API client's folder written":       {without("denyWrite", bin), s.Read},
		"a readable folder not named":           {built, nil},
		"a read folder through a link":          {built, []string{filepath.Join(root, "copies-link", ".bin")}},
	} {
		if err := Check(c.settings, nil, s.Own, s.Data, turn, c.read); !errors.Is(err, ErrUnprotected) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
}

// A registered folder is denied whole and never carved: settings that deny
// what is in it and leave one of the turn's folders in it open would pass
// for a folder of AgentBus's own, and a new file in the project could then
// be written (found in review 2026-11-29, t_e8a630f24993fbbf). The same
// settings pass for a folder of AgentBus's own, where a carve is allowed.
func TestCheckNeverCarvesARegisteredFolder(t *testing.T) {
	root := realTemp(t)
	mkdirs(t, root, "project/src", "project/copy")
	project, src, copy := filepath.Join(root, "project"), filepath.Join(root, "project/src"), filepath.Join(root, "project/copy")
	carved := settingsOf(t, src)
	if err := Check(carved, []string{project}, nil, "", []string{copy}, nil); !errors.Is(err, ErrUnprotected) {
		t.Fatalf("a registered folder, carved: %v, want refused", err)
	}
	if err := Check(carved, nil, []string{project}, "", []string{copy}, nil); err != nil {
		t.Fatalf("the same carve of a folder of AgentBus's own: %v", err)
	}
	if err := Check(settingsOf(t, project), []string{project}, nil, "", []string{copy}, nil); err != nil {
		t.Fatalf("a registered folder denied whole: %v", err)
	}
}

// A path is resolved from its deepest folder that is there, however many
// parts are missing: a registered folder two levels below a link (as
// /tmp/a/b is on macOS, where /tmp is a link) is denied by the path the
// kernel makes it at (found in review 2026-11-29, t_e8a630f24993fbbf).
func TestResolvedFromTheDeepestFolderThere(t *testing.T) {
	root := realTemp(t)
	mkdirs(t, root, "real", "copy")
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(root, "real"), link); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "real/parent/project")
	missing := filepath.Join(link, "parent/project")
	if got := resolved(missing); got != want {
		t.Fatalf("resolved(%s) = %s, want %s", missing, got, want)
	}
	if got := resolved(filepath.Join(link, "a/b/c/d")); got != filepath.Join(root, "real/a/b/c/d") {
		t.Errorf("four missing parts: %s", got)
	}
	set, err := Spec{Dir: filepath.Join(root, "copy"), Deny: []string{missing}}.Settings()
	if err != nil {
		t.Fatal(err)
	}
	deny := set["filesystem"].(map[string]any)["denyWrite"].([]string)
	found := false
	for _, d := range deny {
		found = found || d == want
	}
	if !found {
		t.Errorf("the settings deny %q, want the real path %s", deny, want)
	}
}

// The check accepts two shapes and no other: every Unix socket open, and
// that one key left out (a runner where the open shape lets a command make a
// user namespace, Spec.NoSockets). A wall asked for one shape is never
// started with the other, and the key with any other value is refused.
func TestCheckAcceptsTheTwoShapesOnly(t *testing.T) {
	root := realTemp(t)
	mine, copy := filepath.Join(root, "mine"), filepath.Join(root, "copy")
	mkdirs(t, root, "mine", "copy")
	for _, noSockets := range []bool{false, true} {
		s := Spec{Level: Copy, Dir: copy, Deny: []string{mine}, NoSockets: noSockets}
		set, err := s.Settings()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(set)
		if got := strings.Contains(string(b), "allowAllUnixSockets"); got == noSockets {
			t.Fatalf("NoSockets %v: settings %s", noSockets, b)
		}
		if err := Check(b, []string{mine}, nil, "", []string{copy}, nil); err != nil {
			t.Errorf("NoSockets %v: the builder's own settings refused: %v", noSockets, err)
		}
		if _, _, sockets, _, err := exact(b); err != nil || sockets == noSockets {
			t.Errorf("NoSockets %v: read as sockets %v, %v", noSockets, sockets, err)
		}
		if _, _, err := (Wall{Node: "node", Lib: "index.js"}).Command(filepath.Join(root, fmt.Sprint("wall-", noSockets)), s, []string{"true"}); err != nil {
			t.Errorf("NoSockets %v: Command: %v", noSockets, err)
		}
	}
	open := string(settingsOf(t, mine))
	for name, bad := range map[string]string{
		"sockets set false": strings.Replace(open, `"allowAllUnixSockets":true`, `"allowAllUnixSockets":false`, 1),
		"a list of sockets": strings.Replace(open, `"allowAllUnixSockets":true`, `"allowUnixSockets":["/var/run/docker.sock"]`, 1),
		"local binding out": strings.Replace(open, `"allowLocalBinding":true,`, ``, 1),
	} {
		if bad == open {
			t.Fatalf("%s: the case changed nothing", name)
		}
		if err := Check([]byte(bad), []string{mine}, nil, "", []string{copy}, nil); !errors.Is(err, ErrUnprotected) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
}

// On Linux srt's own tools are named by plain paths outside the copy and
// every folder of AgentBus's, and the shape holds them or is refused: srt
// looks up whichever is not named on PATH, in the copy, and runs it before
// the wall is there (found in review 2026-11-29, t_d30bb016c76d34ec).
func TestCheckNamesSrtsToolsOutsideTheCopy(t *testing.T) {
	root := realTemp(t)
	mkdirs(t, root, "data", "copies/ws_a", "bin", "copies/ws_a/bin")
	data, copyDir, bin := filepath.Join(root, "data"), filepath.Join(root, "copies/ws_a"), filepath.Join(root, "bin")
	ours := []string{data, filepath.Join(root, "copies")}
	tools := func(bwrap, socat, rg string) *Tools { return &Tools{Bwrap: bwrap, Socat: socat, Rg: rg} }
	good := tools(bin+"/bwrap", bin+"/socat", bin+"/rg")
	build := func(tl *Tools) []byte {
		t.Helper()
		set, err := Spec{Dir: copyDir, Own: ours, Tools: tl}.Settings()
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(set)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	check := func(b []byte) error { return Check(b, nil, ours, "", []string{copyDir}, nil) }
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

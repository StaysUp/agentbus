package wall

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var updateBuilt = flag.Bool("update-built", false, "write testdata/built.golden from this build")

// turnBuilt is what the runner starts for one walled turn, as the golden
// file keeps it: the settings, byte for byte, the command line, its
// environment and the folder it starts in.
type turnBuilt struct {
	Name     string
	Settings string
	Line     []string
	Env      []string
	Starts   string
}

// What a turn's wall is built from is byte for byte what it was before srt
// went behind the adapter (testdata/built.golden, saved from 0.7.7): in both
// socket shapes, an agent's own space, a person's folder and a turn on a key,
// as macOS and as Linux build it. Only the test's own folders are named by a
// word in the file.
func TestWhatATurnIsBuiltFromIsUnchanged(t *testing.T) {
	var got []turnBuilt
	for _, linux := range []bool{false, true} {
		got = append(got, builtOn(t, linux)...)
	}
	b, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	file := filepath.Join("testdata", "built.golden")
	if *updateBuilt {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != string(want) {
		t.Errorf("a turn's wall is built from something else than before:\n%s\nwant:\n%s", b, want)
	}
}

func builtOn(t *testing.T, linux bool) []turnBuilt {
	t.Helper()
	root := realTemp(t)
	mkdirs(t, root, "home/.claude/projects", "home/.codex", "data/walls", "work/scratch/s1", "work/temps/t1", "work/homes/a1", "person/project", "cache/mds", "temp")
	for _, f := range []string{"home/.codex/state_5.sqlite", "work/homes/a1/login.json"} {
		if err := os.WriteFile(filepath.Join(root, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	at := func(p string) string { return filepath.Join(root, p) }
	wasPatterns, wasTools, wasMachine, wasTemp := writePatterns, linuxTools, machineWrites, ownTemp
	defer func() { writePatterns, linuxTools, machineWrites, ownTemp = wasPatterns, wasTools, wasMachine, wasTemp }()
	writePatterns, linuxTools = !linux, linux
	machineWrites = func() []Rooted {
		if linux {
			return nil
		}
		return []Rooted{{Root: at("cache"), Rel: "mds/mds.lock"}}
	}
	ownTemp = func() string { return at("temp") }

	person := Spec{Dir: at("person/project"), Keep: []string{at("work/temps/t1"), at("work/homes/a1")}, Own: []string{at("work")}, Data: []string{at("data")},
		State: rootedIn(at("home"), []string{at("home/.claude/projects"), at("home/.codex/state_*.sqlite*")})}
	own := person
	own.Dir = at("work/scratch/s1")
	key := person
	key.Hide = []string{at("work/homes/a1/login.json"), at("home/.codex/auth.json")}
	env := []string{"PATH=/usr/bin:/bin", "HOME=" + at("home"), "TMPDIR=" + at("work/temps/t1"), "CLAUDE_CODE_TMPDIR=" + at("work/temps/t1"),
		"NODE_OPTIONS=--require /x", "BASH_ENV=/x", "SRT_DEBUG=1", "AGENTBUS_TURN=t_1", "ANTHROPIC_BASE_URL=http://127.0.0.1:1"}
	argv := []string{"/bin/claude", "-p", "hello there"}

	var out []turnBuilt
	for _, c := range []struct {
		name      string
		spec      Spec
		own       bool
		noSockets bool
	}{
		{"a person's folder, sockets open", person, false, false},
		{"a person's folder, sockets closed", person, false, true},
		{"an own space, sockets open", own, true, false},
		{"an own space, sockets closed", own, true, true},
		{"a turn on a key", key, false, false},
	} {
		system := "macOS: "
		if linux {
			system = "Linux: "
		}
		b, wallDir := buildTurn(t, root, c.spec, c.own, c.noSockets, env, argv)
		b.Name = system + c.name
		names := strings.NewReplacer(wallDir, "$WALL", root, "$ROOT", self, "$STARTER")
		b.Settings, b.Starts = names.Replace(b.Settings), names.Replace(b.Starts)
		for _, l := range [][]string{b.Line, b.Env} {
			for i := range l {
				l[i] = names.Replace(l[i])
			}
		}
		out = append(out, b)
	}
	return out
}

// buildTurn builds one turn's wall as the runner does.
func buildTurn(t *testing.T, root string, s Spec, own, noSockets bool, env, argv []string) (turnBuilt, string) {
	t.Helper()
	s.Files, s.Network = filepath.Join(root, "data/walls"), NetworkOpen
	if own {
		s.OwnSpace = filepath.Dir(s.Dir)
	}
	h, err := New(goldenLook(t)).Wrap(Result{Engine: Engine, Version: Version, Levels: Levels, NoSockets: noSockets}, s, env, argv)
	if err != nil {
		t.Fatal(err)
	}
	line, started, starts := h.Command()
	dir := filepath.Dir(line[1])
	settings, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(settings); h.Settings() != hex.EncodeToString(sum[:]) {
		t.Errorf("the handle's hash %s is not that of the settings", h.Settings())
	}
	// The programs found here are named as the file names them.
	for i, l := range line {
		line[i] = strings.Replace(l, goldenTools, "/tools", 1)
	}
	return turnBuilt{Settings: strings.ReplaceAll(string(settings), goldenTools, "/tools"), Line: line, Env: started, Starts: starts}, dir
}

// goldenTools is the folder goldenLook finds srt and its tools in.
var goldenTools string

func goldenLook(t *testing.T) func(string) (string, error) {
	t.Helper()
	goldenTools = realTemp(t)
	for _, f := range []string{"srt", "index.js", "node", "bwrap", "socat", "rg"} {
		if err := os.WriteFile(filepath.Join(goldenTools, f), nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	dir := goldenTools
	return func(name string) (string, error) { return filepath.Join(dir, name), nil }
}

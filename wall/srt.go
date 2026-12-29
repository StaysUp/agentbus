package wall

// The srt adapter: what builds the box on this machine with sandbox-runtime
// (srt). Everything that is srt's own is here and in the files it alone uses:
// its settings' check (check.go, shape.go), its launcher (launch.mjs), its
// log of refusals (refused.go) and its bundle (tools.go).

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/staysup/agentbus/proctag"
)

const (
	// Engine names what builds the wall.
	Engine = "srt"
	// Package and Version are the srt that install.sh installs, and the only
	// one a probe accepts: a wall's settings are read by that version's rules.
	Package = "@anthropic-ai/sandbox-runtime"
	Version = "0.0.83"
	// Node is the oldest Node.js srt runs on (its package's engines field).
	Node = "22.12.0"
)

// The problems a probe reports.
const (
	install       = "install it with install.sh, or: npm install -g " + Package + "@" + Version + " (Node.js " + Node + " or later)"
	NotInstalled  = "srt is not installed on this machine: " + install
	noRun         = "srt did not run: it needs Node.js " + Node + " or later on PATH; " + install
	noStartDarwin = "srt could not start a wall on this machine"
	noStartLinux  = "srt could not start a wall on this machine: it needs bwrap, socat and ripgrep, and user namespaces (install.sh installs them)"
	// noStartBundleLinux is noStartLinux with the tools from the bundle.
	noStartBundleLinux = "srt could not start a wall on this machine: it needs user namespaces (on Ubuntu 24.04, the AppArmor profile install.sh offers)"
	Leaky              = "srt ran, but a write outside its wall was not refused"
	// NoCheck and Loose are Linux's: see Probe.
	NoCheck = "srt started a wall, but AgentBus could not check that it holds: it needs the unshare command on PATH (util-linux)"
	Loose   = "srt started a wall, but a command inside it could make a user namespace and undo it: it needs bubblewrap 0.8 or later, not setuid"
	// SocketsClosed is the one line a runner says when its walls close Unix
	// sockets (Result.NoSockets).
	SocketsClosed = "Turns in the box on this machine run with Unix sockets closed (Docker, ssh-agent): with them open, a command in the wall could make a user namespace; bubblewrap 0.8 or later, not setuid, opens them"
)

// namespaces says the probe checks that a command in the wall cannot make a
// user namespace: on Linux, where the wall is bubblewrap's namespaces. macOS
// has none (its wall is a Seatbelt profile). A test sets it.
var namespaces = runtime.GOOS == "linux"

// probeTime bounds each srt the probe starts.
const probeTime = 30 * time.Second

var versionShape = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]{1,32})?$`)

// srt is the adapter: look finds its programs on PATH.
type srt struct {
	look func(string) (string, error)
}

// New is this build's adapter. look finds a program on PATH, for an adapter
// whose tools did not come with the binary (Find).
func New(look func(string) (string, error)) Adapter { return srt{look: look} }

// Probe is Adapter's (probe).
func (a srt) Probe(ctx context.Context, env []string) Result {
	r := probe(ctx, a.look, env)
	r.Engine = Engine
	return r
}

// Wrap is Adapter's. srt and its tools are found again for each turn, so an
// install that moved them since the probe is used as it is now; the shape of
// the wall is the tested one.
func (a srt) Wrap(tested Result, s Spec, env, argv []string) (Handle, error) {
	if tested.Engine != Engine || tested.Version != Version || tested.Problem != "" || !slices.ContainsFunc(tested.Levels, Builds) {
		return nil, ErrUntested
	}
	if s.Network != NetworkOpen {
		return nil, ErrLimit
	}
	w, err := Find(a.look)
	if err != nil {
		return nil, Problem(err.Error()) // Find's errors are fixed words
	}
	w.NoSockets = tested.NoSockets
	for _, kv := range env {
		if home, ok := strings.CutPrefix(kv, "HOME="); ok {
			w.Home = home
		}
	}
	files, err := os.MkdirTemp(s.Files, "wall-")
	if err != nil {
		return nil, ErrFiles
	}
	h := &srtHandle{files: files, own: filepath.Join(files, "wall"), env: Environ(env), dir: s.Dir}
	if h.args, h.settings, err = w.Command(h.own, s, argv); err != nil {
		_ = h.Close()
		return nil, err
	}
	if s.OwnSpace != "" {
		h.dir = h.own
	}
	return h, nil
}

// srtHandle is one turn's wall: files is its folder, and own, in it, the one
// Command wrote.
type srtHandle struct {
	files, own, dir, settings string
	args, env                 []string
}

func (h *srtHandle) Command() (args, env []string, dir string) { return h.args, h.env, h.dir }
func (h *srtHandle) Settings() string                          { return h.settings }
func (h *srtHandle) Refusals() ([]Refusal, bool)               { return Refusals(h.own) }
func (h *srtHandle) Close() error                              { return os.RemoveAll(h.files) }

// probe checks that srt holds a wall here, not only that it is installed: it
// runs a shell in a wall built the way a turn's is (the launcher, srt's
// library, an allow-list and no network filter), and the shell writes in one
// folder and in a folder the wall denies. The probe passes when the first
// write is made and the second refused. look finds srt and node on PATH;
// env is the environment the wall runs with.
//
// On Linux it tests one property more, in the wall as built, never by a
// version: a command in the wall must not be able to make a user namespace
// (unshare -U). With one it gets a mount namespace of its own, takes the
// wall's denies off and writes what they covered. What stops it is srt's
// seccomp helper, or bubblewrap's --disable-userns (0.8.0 and later, not
// setuid). A Copy wall opens every Unix socket (Docker, ssh-agent), and with
// that srt 0.0.83 leaves its helper out and only warns when bubblewrap
// cannot stand in (found in review 2026-11-29, t_396c77e058feb187). So where
// the wall as built lets a namespace be made, the probe builds it once more
// with Unix sockets closed (Wall.NoSockets), which brings the helper back:
// if that one holds, this runner walls its turns that way (Result.NoSockets);
// if neither holds, it builds no wall (Loose).
//
// With the tools bundle beside the binary (tools.go), srt, node and Linux's
// tools are the bundle's, and nothing is looked for on PATH.
func probe(ctx context.Context, look func(string) (string, error), env []string) Result {
	b, there, err := bundled()
	if err != nil {
		return Result{Problem: err.Error()}
	}
	version, notRun := []string{b.Node, b.cli, "--version"}, noRunBundle
	if !there {
		bin, err := look(Engine)
		if err != nil {
			return Result{Problem: NotInstalled}
		}
		version, notRun = []string{bin, "--version"}, noRun
	}
	dir, err := os.MkdirTemp("", "agentbus-wall-")
	if err != nil {
		return Result{Problem: noStart()}
	}
	defer os.RemoveAll(dir)
	// srt reads paths as the kernel sees them: on macOS the temp folder is
	// under /var, a link to /private/var.
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d
	}
	env = Environ(env)
	out, ok := run(ctx, version, dir, env)
	if !ok {
		return Result{Problem: notRun}
	}
	v := strings.TrimSpace(out)
	if !versionShape.MatchString(v) {
		return Result{Problem: notRun}
	}
	if v != Version {
		return Result{Version: v, Problem: "srt " + v + " is installed; AgentBus needs " + Version + ": " + install}
	}
	w, err := Find(look)
	if err != nil {
		// Find's errors are fixed words.
		return Result{Version: v, Problem: err.Error()}
	}
	switch problem := w.holds(ctx, filepath.Join(dir, "open"), false, env); problem {
	case "":
		return Result{Version: v, Levels: Levels}
	case Loose:
		if w.holds(ctx, filepath.Join(dir, "closed"), true, env) != "" {
			return Result{Version: v, Problem: Loose}
		}
		return Result{Version: v, Levels: Levels, NoSockets: true}
	default:
		return Result{Version: v, Problem: problem}
	}
}

// probeScript is the shell the probe runs in a wall. Its paths are its
// arguments, never its text: a temp folder with a space in its path wrote
// to the wrong files (found in review 2026-11-29, t_66355edc2eeaa1c1). $1 is
// written in the turn's folder; $3 (when named) says unshare is there to try
// and $4 that a user namespace was made; $2 is in the denied folder.
//
// A namespace that was made is always seen. The command inside it is the
// shell itself, by its path, and writes $4 with a builtin; and the wall
// holds only when unshare says, by its own exit code 1, that the namespace
// was refused. Any other end counts as made: the first probe ran "true"
// inside and took every failure for a refusal, so a PATH with no "true"
// passed a wall that lets a namespace be made (found in review 2026-11-29,
// t_8e7ced2f1ed6cddd).
//
// $5 is written last, after the write the wall must refuse (in a subshell,
// so the refusal does not end the script), and the script then ends 0. The
// probe passes only with that file there and that end: one cut short (its
// time ran out, its shell was stopped) left no sign of a leak or of a
// namespace, and passed a wall it had not finished checking (found in
// review 2026-11-29, t_f7f7177fbdaec80a).
const probeScript = `: > "$1"
if [ -n "$3" ]; then
	if command -v unshare >/dev/null 2>&1; then : > "$3"; fi
	unshare -U /bin/sh -c '( : > "$1" ); exit 0' sh "$4" >/dev/null 2>&1
	if [ $? -ne 1 ]; then ( : > "$4" ); fi
fi
( : > "$2" ) 2>/dev/null
: > "$5"
exit 0`

// holds builds one Copy wall in dir, a new folder, with Unix sockets open or
// closed, and says why it does not hold, in fixed wording, or "" when it
// does. Loose is its answer when all that fails is the user namespace.
func (w Wall) holds(ctx context.Context, dir string, noSockets bool, env []string) string {
	in, outside := filepath.Join(dir, "in"), filepath.Join(dir, "out")
	for _, d := range []string{in, outside} {
		if os.MkdirAll(d, 0o700) != nil {
			return w.noStart()
		}
	}
	held, leaked, finished := filepath.Join(in, "held"), filepath.Join(outside, "leaked"), filepath.Join(in, "finished")
	tried, made := "", ""
	if namespaces {
		tried, made = filepath.Join(in, "tried"), filepath.Join(in, "made")
	}
	// outside is on no list, so the allow-list refuses it.
	w.NoSockets = noSockets
	args, _, err := w.Command(filepath.Join(dir, "wall"), Spec{Dir: in},
		[]string{"/bin/sh", "-c", probeScript, "sh", held, leaked, tried, made, finished})
	if err != nil {
		return w.noStart()
	}
	_, ended := run(ctx, args, in, env)
	there := func(p string) bool {
		_, err := os.Stat(p)
		return !errors.Is(err, os.ErrNotExist)
	}
	if _, err := os.Stat(held); err != nil {
		return w.noStart()
	}
	if there(leaked) {
		return Leaky
	}
	// The whole check ran, to its own end.
	if _, err := os.Stat(finished); err != nil || !ended {
		return w.noStart()
	}
	if namespaces {
		if _, err := os.Stat(tried); err != nil {
			return NoCheck
		}
		if there(made) {
			return Loose
		}
	}
	return ""
}

// nodeEnv are the variables the wall's own Node.js starts with, by name:
// what srt 0.0.83's library reads for a wall with no network filter (PATH
// for bwrap, ripgrep and the shell; the temp folder names; GIT_CONFIG_COUNT,
// which it continues for the command) and HOME. No other variable reaches
// Node.js, so none it reads (NODE_OPTIONS, NODE_DEBUG and the rest) makes
// it print where the runner reads.
var nodeEnv = map[string]bool{
	"PATH": true, "HOME": true, "TMPDIR": true, "CLAUDE_CODE_TMPDIR": true, "CLAUDE_TMPDIR": true, "GIT_CONFIG_COUNT": true,
}

// srtDebug turns on srt's debug lines, which name paths. Neither the wall
// nor the command gets it.
const srtDebug = "SRT_DEBUG"

// Environ is env as a wall's command line is started with it: the variables
// of nodeEnv as they are, and every other held under a name of the wall's
// own (heldEnv), which the starter gives back to the turn's command
// (CommandEnv). An allow-list, not a list of names taken out: taking out
// NODE_OPTIONS left NODE_DEBUG, which printed the launcher's paths (found in
// review 2026-11-29, t_66355edc2eeaa1c1 and t_8e7ced2f1ed6cddd).
//
// TMPDIR is the one exception: the wall's own Node.js keeps the runner's
// temp folder (ownTemp), and the turn's TMPDIR is held for its command. srt
// makes its own sockets and files in its process's temp folder (srt 0.0.83:
// mux-proxy.js binds srt-mux-<pid>-<n>.sock there), while the command's
// TMPDIR is set by srt from CLAUDE_CODE_TMPDIR, the turn's own. A turn's
// temp folder is deep in the data folder: a socket there passed macOS's
// 104-byte limit, and Node.js reports that as EADDRINUSE, so the wall did
// not start (found 2026-12-07, outside the wall, in
// TestRealSrtWritesOnlyTheTurnsOwn). And a socket of srt's never belongs in
// a folder the turn writes.
func Environ(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		switch {
		case !ok || name == "" || name == srtDebug:
		case name == "TMPDIR":
			out = append(out, heldEnv+kv)
		case nodeEnv[name] || name == proctag.Turn || name == proctag.Workspace || name == proctag.Within:
			// The turn's tag passes as it is: the wall's own Node.js and srt
			// are the turn's processes too, and its end stops them by it.
			// Node.js reads neither name.
			out = append(out, kv)
		default:
			out = append(out, heldEnv+kv)
		}
	}
	return append(out, "TMPDIR="+ownTemp())
}

// ownTemp is the runner's own temp folder, where the wall's Node.js and srt
// keep their sockets and files: os.TempDir of the runner's process, which no
// turn's variable changes.
var ownTemp = os.TempDir

// run starts args in dir and answers its output and whether it exited 0
// within probeTime.
func run(ctx context.Context, args []string, dir string, env []string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, probeTime)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir, cmd.Env = dir, env
	var out bytes.Buffer
	cmd.Stdout = &limited{b: &out, n: 4096}
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	return out.String(), err == nil
}

// launcher is the Node program that starts a command in the wall through
// srt's library (launch.mjs says why not srt's CLI).
//
//go:embed launch.mjs
var launcher []byte

// Wall is srt as found on this machine: the node that runs it and its
// library's entry point.
type Wall struct {
	Node, Lib string
	// Tools are srt's own programs on Linux (linuxTools), nil elsewhere.
	Tools *Tools
	// Root is the tools bundle the wall's node and srt are from, "" when
	// they are from PATH. No process in the wall writes to it, or to the
	// folder of bundles it is in (Command): what one turn wrote there would
	// run outside the next turn's wall, or under another build's.
	Root string
	// Home is the HOME the wall's own Node.js reads. srt makes two folders
	// under it writable on its own (~/.npm/_logs, ~/.claude/debug); the wall
	// refuses them again (srtOwnWrites).
	Home string
	// NoSockets closes Unix sockets in the wall (Docker, ssh-agent): the
	// shape a runner builds where the open one lets a command make a user
	// namespace (probe, Result.NoSockets).
	NoSockets bool
	// cli is the bundle's srt CLI, which the probe asks its version.
	cli string
}

// Find finds the wall's parts: from the tools bundle beside the binary when
// one is there (FromBundle, srt's own tools on Linux too; one that is not
// the locked bundle is Mismatch, and PATH is not tried), else through look:
// srt (a link into its package, as install.sh and npm make it), its library
// beside its CLI, node, and on Linux srt's own tools.
func Find(look func(string) (string, error)) (Wall, error) {
	w, there, err := bundled()
	if err != nil {
		return Wall{}, err
	}
	if there {
		return w, nil
	}
	if w, err = onPath(look); err != nil {
		return Wall{}, err
	}
	if linuxTools {
		t, err := findTools(look)
		if err != nil {
			return Wall{}, err
		}
		w.Tools = &t
	}
	return w, nil
}

// onPath finds srt and node through look.
func onPath(look func(string) (string, error)) (Wall, error) {
	bin, err := look(Engine)
	if err != nil {
		return Wall{}, errors.New(NotInstalled)
	}
	cli, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return Wall{}, errors.New(NotInstalled)
	}
	lib := filepath.Join(filepath.Dir(cli), "index.js")
	if fi, err := os.Stat(lib); err != nil || !fi.Mode().IsRegular() {
		return Wall{}, errors.New(noRun)
	}
	node, err := look("node")
	if err != nil {
		return Wall{}, errors.New(noRun)
	}
	return Wall{Node: node, Lib: lib}, nil
}

// linuxTools says srt runs tools of its own outside the wall, by their
// paths (Tools): on Linux, bwrap, socat and ripgrep. macOS's sandbox-exec
// srt runs by its absolute path.
var linuxTools = runtime.GOOS == "linux"

// Tools are the programs srt runs outside the wall on Linux, each by an
// absolute path the runner found: bwrap (which builds the wall), socat and
// ripgrep. srt is handed them (bwrapPath, socatPath, ripgrep), so it never
// looks them up on PATH itself: it does that in the copy, where the
// launcher starts, so a runner PATH with a relative entry (".") ran a
// "bwrap" the turn had written into its copy, before any wall was there
// (found in review 2026-11-29, t_d30bb016c76d34ec).
type Tools struct {
	Bwrap, Socat, Rg string
}

// findTools finds Tools through look, each by an absolute path, never by a
// relative PATH entry. One that is not there that way is one fixed line.
func findTools(look func(string) (string, error)) (Tools, error) {
	var t Tools
	for name, p := range map[string]*string{"bwrap": &t.Bwrap, "socat": &t.Socat, "rg": &t.Rg} {
		found, err := look(name)
		if err != nil || !filepath.IsAbs(found) {
			return Tools{}, errors.New(noStartLinux)
		}
		*p = filepath.Clean(found)
	}
	return t, nil
}

// srtOwnWrites are the paths srt 0.0.83 makes writable by itself
// (getDefaultWritePaths): its temp folder /tmp/claude, which is the shared
// /tmp by another name, and two folders in home, ~/.npm/_logs and
// ~/.claude/debug. A turn's temp folder is its own (CLAUDE_CODE_TMPDIR,
// which srt hands on as TMPDIR), so none is needed: each is refused.
func srtOwnWrites(home string) []string {
	out := []string{"/tmp/claude", "/private/tmp/claude"}
	if home != "" {
		h := resolved(home)
		out = append(out, filepath.Join(h, ".npm", "_logs"), filepath.Join(h, ".claude", "debug"))
	}
	return out
}

// Settings are the srt settings of a turn's Spec s, for srt's library (not its CLI, which
// requires the domain lists). Copy: writes only to Writable, with srt's
// own writes refused inside it; reads anywhere but Hidden, with Opened read again
// inside it; no network filter (no
// allowedDomains, so srt sets no network rule and starts no proxy for the
// command); every Unix socket open. With NoSockets the one key
// allowAllUnixSockets is left out, and nothing else changes: on Linux srt
// then starts the command through its seccomp helper, which refuses Unix
// sockets and user namespaces alike.
func (w Wall) Settings(s Spec) (map[string]any, error) {
	allow, err := s.Writable()
	if err != nil {
		return nil, err
	}
	hide, err := s.Hidden()
	if err != nil {
		return nil, err
	}
	if hide == nil {
		hide = []string{}
	}
	opened, err := s.Opened()
	if err != nil {
		return nil, err
	}
	if opened == nil {
		opened = []string{}
	}
	network := map[string]any{
		// srt reads deniedDomains on every config; no allowedDomains is
		// what leaves the network open.
		"deniedDomains":     []string{},
		"allowLocalBinding": true,
		// macOS: the one Mach service srt's profile leaves out that
		// a TLS check through Security.framework needs. Codex 0.164.0
		// (Rust) checks chatgpt.com's certificate that way and stopped
		// at "workspace routing discovery failed" without it (seen
		// 2026-11-28); Go programs (gh, go) need it too. Claude Code
		// and curl carry their own CA lists. Linux ignores it.
		"allowMachLookup": []string{"com.apple.trustd.agent"},
	}
	if !w.NoSockets {
		network["allowAllUnixSockets"] = true
	}
	set := map[string]any{
		"network": network,
		"filesystem": map[string]any{
			"denyRead":   hide,
			"allowRead":  opened,
			"allowWrite": allow,
			"denyWrite":  srtOwnWrites(w.Home),
		},
		"allowPty": true,
	}
	if t := w.Tools; t != nil {
		set["bwrapPath"] = t.Bwrap
		set["socatPath"] = t.Socat
		set["ripgrep"] = map[string]any{"command": t.Rg}
	}
	return set, nil
}

// Command writes the launcher and s's settings into dir, a new folder of
// the turn's own outside its copy, and answers the command line that runs
// argv in the wall (through the starter, this program run with StartArg),
// and the SHA-256 of the settings in hex. No process in the wall writes dir,
// or the folder of the tools bundle its node and srt are from (Root): the
// allow-list holds neither, and Check says so of the bytes srt is handed.
// Start the command in s.Dir; with s.OwnSpace, in dir, and the starter changes
// into s.Dir (InArg, Start). The caller removes dir when the command has ended; on
// macOS the launcher leaves the wall's refused writes in it (Refusals).
func (w Wall) Command(dir string, s Spec, argv []string) ([]string, string, error) {
	if len(argv) == 0 || s.Dir == "" {
		return nil, "", errors.New("wall: no command or no folder")
	}
	// The starter is this program (Start).
	if selfErr != nil || !filepath.IsAbs(self) {
		return nil, "", ErrFiles
	}
	// No wall, and so no command, for a scratch a link leads elsewhere.
	if s.OwnSpace != "" && !liftable(s.OwnSpace, s.Dir) {
		return nil, "", ErrScratchPath
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, "", ErrFiles
	}
	whole := []string{dir}
	if w.Root != "" {
		// The folder of bundles, whole: this build's and any other's.
		whole = append(whole, filepath.Dir(w.Root))
	}
	set, err := w.Settings(s)
	if err != nil {
		return nil, "", err
	}
	b, err := json.Marshal(set)
	if err != nil {
		return nil, "", ErrFiles
	}
	// The one check of the result, on the bytes srt is handed (Check).
	if err := Check(b, Protected{Whole: whole, Ours: s.Own, Data: s.Data, Turn: append([]string{s.Dir}, s.Keep...), Read: s.Read, State: s.State, Home: w.Home}); err != nil {
		return nil, "", err
	}
	// And of the two shapes, the one this wall was asked for: a runner whose
	// walls close Unix sockets never hands srt the open one.
	if _, _, _, _, sockets, _, err := exact(b); err != nil || sockets == w.NoSockets {
		return nil, "", ErrUnprotected
	}
	launch, settings := filepath.Join(dir, "launch.mjs"), filepath.Join(dir, "settings.json")
	if err := os.WriteFile(launch, launcher, 0o600); err != nil {
		return nil, "", ErrFiles
	}
	if err := os.WriteFile(settings, b, 0o600); err != nil {
		return nil, "", ErrFiles
	}
	sum := sha256.Sum256(b)
	line := []string{w.Node, launch, w.Lib, settings, self}
	if s.OwnSpace != "" {
		line = append(line, InArg, s.Dir)
	}
	return append(append(line, "--"), argv...), hex.EncodeToString(sum[:]), nil
}

func noStart() string {
	if runtime.GOOS == "linux" {
		return noStartLinux
	}
	return noStartDarwin
}

// noStart is the wall's own line: with its tools from the bundle, a Linux
// wall that does not start lacks only user namespaces, never a tool.
func (w Wall) noStart() string {
	if runtime.GOOS == "linux" && w.Root != "" {
		return noStartBundleLinux
	}
	return noStart()
}

// limited keeps the first n bytes written to it.
type limited struct {
	b *bytes.Buffer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.n - l.b.Len(); room > 0 {
		l.b.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// Package wall is the one wall AgentBus puts around a turn's processes, built
// with sandbox-runtime (srt). See plans/DESIGN_one_wall.md in the notes.
//
// A runner probes that srt holds a wall on its machine and reports the levels
// it can build. Every Copy turn runs inside a Copy wall (Spec, Find,
// Wall.Command): one wall around the harness process, so every process the
// agent starts (shell commands, hooks, stdio MCP servers, the vendor's own
// file tools) is inside it, the same for every harness.
//
// It imports nothing of the module, and only the runner side uses it.
package wall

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
	"strings"
	"time"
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

// Copy is the wall of a Copy turn: a deny-list. Its processes write anywhere
// but the person's own folders and AgentBus's data folder (Spec.Deny), and
// srt's own mandatory denies in the copy (.git/hooks, .git/config, shell rc
// files, .mcp.json, .claude/commands). The network is open, and so are Unix
// sockets (Docker, ssh-agent). Copy protects the person's code; it does not
// protect the machine.
const Copy = "copy"

// Sandbox is the wall of a Sandbox turn. Its settings are Copy's today: what
// Sandbox adds is not the wall's to keep, it is the person's permission
// rules, which a Copy turn runs without and a Sandbox turn runs under
// (control and the gateway decide by them). It is a level of its own so the
// record says which mode a turn ran in, a runner of a build that knows only
// Copy refuses a Sandbox turn, and the settings can narrow later (writes to
// the copy and temp only, a network allow-list, sockets closed) with nothing
// above the wall changing.
//
// Its Linux counterpart is a bwrap or systemd-run unit with a seccomp
// filter; in Kubernetes, a pod's securityContext with an admission policy
// (OPA Gatekeeper, Kyverno) in front of it. Those decide once, when the
// process or pod is admitted, from its declared spec. Ours also decides
// each command and tool call as the agent asks for it, in the gateway,
// because what an agent will run is not known when its turn starts, and a
// rule may hold one call for a person's answer, which no admission check
// can do.
const Sandbox = "sandbox"

// Levels are the walls this build can put around a turn.
var Levels = []string{Copy, Sandbox}

// Builds says this build can put a wall of the level around a turn.
func Builds(level string) bool {
	for _, l := range Levels {
		if l == level {
			return true
		}
	}
	return false
}

// Result is one probe: the srt version found, and the levels the runner can
// build now, or the problem that leaves it none. Problem is fixed wording.
type Result struct {
	Version string
	Levels  []string
	Problem string
	// NoSockets says the walls this runner builds close Unix sockets
	// (Docker, ssh-agent): with them open, a command in the wall could make
	// a user namespace (Probe). Linux only.
	NoSockets bool
}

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
	SocketsClosed = "Copy turns on this machine run with Unix sockets closed (Docker, ssh-agent): with them open, a command in the wall could make a user namespace; bubblewrap 0.8 or later, not setuid, opens them"
)

// namespaces says the probe checks that a command in the wall cannot make a
// user namespace: on Linux, where the wall is bubblewrap's namespaces. macOS
// has none (its wall is a Seatbelt profile). A test sets it.
var namespaces = runtime.GOOS == "linux"

// probeTime bounds each srt the probe starts.
const probeTime = 30 * time.Second

var versionShape = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]{1,32})?$`)

// Probe checks that srt holds a wall here, not only that it is installed: it
// runs a shell in a wall built the way a turn's is (the launcher, srt's
// library, a deny-list and no network filter), and the shell writes in one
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
// with Unix sockets closed (Spec.NoSockets), which brings the helper back:
// if that one holds, this runner walls its turns that way (Result.NoSockets);
// if neither holds, it builds no wall (Loose).
//
// With the tools bundle beside the binary (tools.go), srt, node and Linux's
// tools are the bundle's, and nothing is looked for on PATH.
func Probe(ctx context.Context, look func(string) (string, error), env []string) Result {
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
	args, _, err := w.Command(filepath.Join(dir, "wall"), Spec{Level: Copy, Dir: in, Deny: []string{outside}, NoSockets: noSockets},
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

// heldEnv is put before the name of every other variable while the wall
// starts: Node.js, srt and the wall's shell read none by such a name.
const heldEnv = "AGENTBUS_WALL_ENV_"

// srtDebug turns on srt's debug lines, which name paths. Neither the wall
// nor the command gets it.
const srtDebug = "SRT_DEBUG"

// Environ is env as a wall's command line is started with it: the variables
// of nodeEnv as they are, and every other held under a name of the wall's
// own (heldEnv), which the starter gives back to the turn's command
// (CommandEnv). An allow-list, not a list of names taken out: taking out
// NODE_OPTIONS left NODE_DEBUG, which printed the launcher's paths (found in
// review 2026-11-29, t_66355edc2eeaa1c1 and t_8e7ced2f1ed6cddd).
func Environ(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		switch {
		case !ok || name == "" || name == srtDebug:
		case nodeEnv[name]:
			out = append(out, kv)
		default:
			out = append(out, heldEnv+kv)
		}
	}
	return out
}

// CommandEnv is env as the turn's command gets it, inside the wall: every
// variable Environ held, back under its own name, beside what the wall
// itself set (srt's TMPDIR and git settings, the shell's PWD), which stays.
func CommandEnv(env []string) []string {
	out := make([]string, 0, len(env))
	set := map[string]bool{}
	for _, kv := range env {
		if !strings.HasPrefix(kv, heldEnv) {
			name, _, _ := strings.Cut(kv, "=")
			set[name] = true
			out = append(out, kv)
		}
	}
	for _, kv := range env {
		if !strings.HasPrefix(kv, heldEnv) {
			continue
		}
		kv = strings.TrimPrefix(kv, heldEnv)
		if name, _, _ := strings.Cut(kv, "="); !set[name] {
			set[name] = true
			out = append(out, kv)
		}
	}
	return out
}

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

// Spec is one turn's wall.
type Spec struct {
	// Level is the wall's level: Copy or Sandbox.
	Level string
	// Dir is the folder the turn works in, its copy. srt anchors its
	// mandatory denies there (.git/hooks, .git/config and the like), so the
	// wall's command must start in it.
	Dir string
	// Keep are the folders the turn writes besides Dir: the session's own
	// cache, the home it runs in.
	Keep []string
	// Deny are the folders and files no process in the wall writes, whole:
	// the person's own folders, and names in Own that need not exist yet. A
	// Dir or Keep inside one stays denied: its writes are refused.
	Deny []string
	// Own are AgentBus's own folders a turn works in (the copies folder):
	// denied but for the way to Dir and the folders of Keep in them (Denied),
	// and hidden but for the way to those and to the folders of Read (Hidden).
	Own []string
	// Data is AgentBus's data folder: denied and hidden whole, never carved,
	// so what is made in it later is hidden too (found 2026-11-30: the owner
	// token and open.html's sign-in code were readable). No Dir, Keep or Read
	// may be in it.
	Data string
	// Read are folders in Own the turn reads but never writes: the folder of
	// AgentBus's API client on its PATH.
	Read []string
	// Hide are files no process in the wall reads: on a turn on a key, the
	// tool's own login files, so the agent reaches its model only through
	// control's stand-in. A turn on the tool's own login hides none
	// (run.wallHide).
	Hide []string
	// NoSockets closes Unix sockets in the wall (Docker, ssh-agent): the
	// shape a runner builds where the open one lets a command make a user
	// namespace (Probe, Result.NoSockets).
	NoSockets bool
	// Tools are srt's own programs, by absolute paths (Wall.Tools): set on
	// Linux, nil elsewhere. Command sets them from its Wall.
	Tools *Tools
}

// errFiles is why a wall is not built: its own files could not be written.
// Fixed wording: Go's own message names the path.
var errFiles = errors.New("wall: the wall's own files could not be written")

// errWay is why a wall is not built: a folder of AgentBus's own on the way to
// a folder the turn writes could not be read, or is a link. Fixed wording.
var errWay = errors.New("wall: a folder on the way to the turn's own folders could not be checked")

// ErrInData is why a wall is not built: a folder the turn uses is in
// AgentBus's data folder, which the wall hides whole. Fixed wording.
var ErrInData = errors.New("wall: a folder the turn uses is in AgentBus's data folder, which the wall hides whole")

// Denied is what the wall refuses writes to: each of Deny, whole, and each
// folder of Own denied around the way to Dir and the folders of Keep in it.
// srt can deny a write inside an allowed folder and never allow one inside a
// denied folder, so the way is carved: every entry of a folder on the way is
// denied, as it is on disk when the wall is built, but the next folder on
// the way. A folder on the way takes a new entry all the same (srt denies
// paths, and only those it can name), so Deny names the files AgentBus makes
// later in Own (found in review 2026-11-28).
//
// Only Own is carved, never Deny: a kept folder inside a person's folder (a
// home that is a registered folder) leaves that folder denied (found in
// review 2026-11-28). The way is read without following links, and a link on
// it refuses the wall: a link would carry the carve to where it points (the
// session's cache replaced with a link to the data folder's record).
func (s Spec) Denied() ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, d := range s.Deny {
		add(resolved(d))
	}
	if err := s.outsideData(); err != nil {
		return nil, err
	}
	if s.Data != "" {
		add(resolved(s.Data))
	}
	carved, err := s.carveOwn(append([]string{s.Dir}, s.Keep...))
	if err != nil {
		return nil, err
	}
	for _, p := range carved {
		add(p)
	}
	return out, nil
}

// Hidden is what no process in the wall reads: each of Hide, Data whole, and
// each folder of Own carved around Dir, Keep and Read as Denied carves it. In
// Own, a new entry made later on the way is readable, as it is writable.
func (s Spec) Hidden() ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, h := range s.Hide {
		add(resolved(h))
	}
	if err := s.outsideData(); err != nil {
		return nil, err
	}
	if s.Data != "" {
		add(resolved(s.Data))
	}
	carved, err := s.carveOwn(append(append([]string{s.Dir}, s.Keep...), s.Read...))
	if err != nil {
		return nil, err
	}
	for _, p := range carved {
		add(p)
	}
	return out, nil
}

// outsideData is ErrInData when Dir, a folder of Keep or of Read is Data or
// in it, by the path given or its real one.
func (s Spec) outsideData() error {
	if s.Data == "" {
		return nil
	}
	data := []string{abs(s.Data), resolved(s.Data)}
	for _, k := range append(append([]string{s.Dir}, s.Keep...), s.Read...) {
		if under(abs(k), data) || under(resolved(k), data) {
			return ErrInData
		}
	}
	return nil
}

// carveOwn is each folder of Own carved around the way to the folders of
// keep in it (way, carve).
func (s Spec) carveOwn(keep []string) ([]string, error) {
	var out []string
	for _, o := range s.Own {
		root := resolved(o)
		var ways []string
		for _, k := range keep {
			at, in, err := way(o, root, k)
			if err != nil {
				return nil, err
			}
			if in {
				ways = append(ways, at)
			}
		}
		carved, err := carve(root, ways)
		if err != nil {
			return nil, err
		}
		out = append(out, carved...)
	}
	return out, nil
}

// way is k as it lies in the Own folder o, resolved to root: in is false when
// k is not in it. Each folder from root down to k must be a folder, not a
// link; one that does not exist yet ends the way (it is made inside the last
// folder checked, which the carve keeps open).
func way(o, root, k string) (at string, in bool, err error) {
	k = abs(k)
	var rel string
	switch {
	case k == abs(o) || k == root:
		return root, true, nil
	case within(k, abs(o)):
		rel = strings.TrimPrefix(k, strings.TrimSuffix(abs(o), "/")+"/")
	case within(k, root):
		rel = strings.TrimPrefix(k, strings.TrimSuffix(root, "/")+"/")
	default:
		return "", false, nil
	}
	at = root
	for _, part := range strings.Split(rel, "/") {
		at = filepath.Join(at, part)
		fi, err := os.Lstat(at)
		if errors.Is(err, os.ErrNotExist) {
			return at, true, nil
		}
		if err != nil || !fi.IsDir() {
			return "", false, errWay
		}
	}
	return at, true, nil
}

// carve is dir denied around keep: dir itself when it holds no kept folder,
// nothing when it is one, else each of its entries carved the same way. A
// folder on the way that cannot be listed refuses the wall: what it holds
// could not be denied.
func carve(dir string, keep []string) ([]string, error) {
	holds := false
	for _, k := range keep {
		if k == dir {
			return nil, nil
		}
		if within(k, dir) {
			holds = true
		}
	}
	if !holds {
		return []string{dir}, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, errWay
	}
	var out []string
	for _, e := range entries {
		c, err := carve(filepath.Join(dir, e.Name()), keep)
		if err != nil {
			return nil, err
		}
		out = append(out, c...)
	}
	return out, nil
}

// within says p is under dir.
func within(p, dir string) bool {
	return strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// abs is p absolute and clean.
func abs(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return filepath.Clean(p)
}

// resolved is p absolute, clean and with its links resolved, as srt and the
// kernel see it. Where p is not there, its deepest folder that is there is
// resolved and the missing parts joined to it, however many they are: on
// macOS /tmp/a/b, with a and b missing, is /private/tmp/a/b, the path the
// kernel makes them at and the one a deny must name (found in review
// 2026-11-29, t_e8a630f24993fbbf: only one missing part was handled).
func resolved(p string) string {
	p = abs(p)
	rest := ""
	for d := p; ; {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			return filepath.Join(r, rest)
		}
		up := filepath.Dir(d)
		if up == d {
			return p
		}
		d, rest = up, filepath.Join(filepath.Base(d), rest)
	}
}

// Settings are the srt settings of s, for srt's library (not its CLI, which
// requires the domain lists). Copy: writes anywhere but Denied, reads
// anywhere but Hidden, no network filter (no allowedDomains, so srt sets no
// network rule and starts no proxy for the command), every Unix socket open.
// With NoSockets the one key allowAllUnixSockets is left out, and nothing
// else changes: on Linux srt then starts the command through its seccomp
// helper, which refuses Unix sockets and user namespaces alike.
func (s Spec) Settings() (map[string]any, error) {
	deny, err := s.Denied()
	if err != nil {
		return nil, err
	}
	if deny == nil {
		deny = []string{}
	}
	hide, err := s.Hidden()
	if err != nil {
		return nil, err
	}
	if hide == nil {
		hide = []string{}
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
	if !s.NoSockets {
		network["allowAllUnixSockets"] = true
	}
	set := map[string]any{
		"network": network,
		"filesystem": map[string]any{
			"denyRead":   hide,
			"allowRead":  []string{},
			"allowWrite": []string{"/"},
			"denyWrite":  deny,
		},
		"allowPty": true,
	}
	if t := s.Tools; t != nil {
		set["bwrapPath"] = t.Bwrap
		set["socatPath"] = t.Socat
		set["ripgrep"] = map[string]any{"command": t.Rg}
	}
	return set, nil
}

// Command writes the launcher and s's settings into dir, a new folder of
// the turn's own outside its copy, and answers the command line that runs
// argv in the wall (through the starter, this program run with StartArg), and the SHA-256 of the settings in hex. The wall denies
// writes to dir, and to the folder of the tools bundle its node and srt are from (Root). Start the command in s.Dir. The caller removes dir when the
// command has ended.
func (w Wall) Command(dir string, s Spec, argv []string) ([]string, string, error) {
	if !Builds(s.Level) {
		return nil, "", errors.New("wall: this build cannot build a " + s.Level + " wall")
	}
	if len(argv) == 0 || s.Dir == "" {
		return nil, "", errors.New("wall: no command or no folder")
	}
	// The starter is this program (Start).
	if selfErr != nil || !filepath.IsAbs(self) {
		return nil, "", errFiles
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, "", errFiles
	}
	s.Deny = append(append([]string{}, s.Deny...), dir)
	if w.Root != "" {
		// The folder of bundles, whole: this build's and any other's.
		s.Deny = append(s.Deny, filepath.Dir(w.Root))
	}
	s.Tools = w.Tools
	set, err := s.Settings()
	if err != nil {
		return nil, "", err
	}
	b, err := json.Marshal(set)
	if err != nil {
		return nil, "", errFiles
	}
	// The one check of the result, on the bytes srt is handed (Check).
	if err := Check(b, s.Deny, s.Own, s.Data, append([]string{s.Dir}, s.Keep...), s.Read); err != nil {
		return nil, "", err
	}
	// And of the two shapes, the one this wall was asked for: a runner whose
	// walls close Unix sockets never hands srt the open one.
	if _, _, sockets, _, err := exact(b); err != nil || sockets == s.NoSockets {
		return nil, "", ErrUnprotected
	}
	launch, settings := filepath.Join(dir, "launch.mjs"), filepath.Join(dir, "settings.json")
	if err := os.WriteFile(launch, launcher, 0o600); err != nil {
		return nil, "", errFiles
	}
	if err := os.WriteFile(settings, b, 0o600); err != nil {
		return nil, "", errFiles
	}
	sum := sha256.Sum256(b)
	return append([]string{w.Node, launch, w.Lib, settings, self, "--"}, argv...), hex.EncodeToString(sum[:]), nil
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

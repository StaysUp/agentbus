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
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Copy is the wall of a Copy turn: an allow-list of writes. Its processes
// write only the turn's copy (Spec.Dir), the turn's own folders (Spec.Keep:
// its private temp folder, its agent's cache, the session's home) and each agent
// CLI's state (Spec.State), and on macOS the one Keychain lock file
// (keychainLock). Everything else is refused: the person's code wherever it
// is, the home's config files, the shared /tmp and /private/var/folders,
// /opt/homebrew and /Applications. srt's own mandatory denies hold inside
// the copy too (.git/hooks, .git/config, shell rc files, .mcp.json,
// .claude/commands). The network is open, and so are Unix sockets (Docker,
// ssh-agent). The agent can only change its own copy; the person's code
// changes only through Apply.
const Copy = "copy"

// Levels are the walls this build can put around a turn.
var Levels = []string{Copy}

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

// Spec is one turn's wall.
type Spec struct {
	// Level is the wall's level: Copy.
	Level string
	// Dir is the folder the turn works in, its copy. srt anchors its
	// mandatory denies there (.git/hooks, .git/config and the like), so the
	// wall's command must start in it, but with Lift.
	Dir string
	// Lift, for a boxed scratch, is the runner's folder of scratches: Dir is
	// a scratch in it. The wall is then started in its own folder (Command's
	// dir), which is on no write list and hidden, so srt anchors its guard of
	// git's names there, and the starter changes into Dir (InArg, Start). The
	// settings are the same bytes. Command builds no wall unless Dir's real
	// path is its plain path, a folder of Lift's own (ErrScratchPath).
	// Empty, the wall is as it always was.
	Lift string
	// Keep are the folders the turn writes besides Dir, whole: its private
	// temp folder, its agent's cache, and the session's own home when
	// the turn runs in one. Never the person's home.
	Keep []string
	// State are the paths of the person's each agent CLI writes as it runs,
	// its state and never its config (harness.State: below the person's home,
	// or below the CLI's own config folder when a variable names it), each
	// as the folder it belongs in and a path below it: a folder, a file, or
	// on macOS a last part with "*" in it (a pattern, such as Codex's
	// state_*.sqlite*). On Linux srt drops a pattern, so a pattern is put in
	// as the regular files it matches on disk when the wall is built, never a
	// folder. One with a link anywhere below its folder is left off the list
	// (rootedPaths).
	State []Rooted
	// Home is the HOME the wall's own Node.js reads. srt makes two folders
	// under it writable on its own (~/.npm/_logs, ~/.claude/debug); the wall
	// refuses them again (srtOwnWrites).
	Home string
	// Own are AgentBus's own folders a turn works in (the runner's work
	// folder): hidden whole, with only Dir, the folders of Keep in them and
	// the folders of Read opened again (Hidden, Opened), so what another
	// session makes there later is hidden too. What the turn writes there is
	// only its own, by the allow-list.
	Own []string
	// Data are AgentBus's folders no turn reaches: the runner's own state
	// folder, and on a laptop control's data folder. Each is hidden whole,
	// with nothing opened in it, so what is made in it later is hidden too (found
	// 2026-11-30: an API key and open.html's sign-in code were readable). No
	// Dir, Keep or Read may be in one.
	Data []string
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

// ErrFiles is why a wall is not built: its own files could not be written.
// Fixed wording: Go's own message names the path.
var ErrFiles = errors.New("wall: the wall's own files could not be written")

// ErrWay is why a wall is not built: a folder of AgentBus's own on the way to
// a folder the turn uses could not be read, or is a link. Fixed wording.
var ErrWay = errors.New("wall: a folder on the way to the turn's own folders could not be checked")

// ErrScratchPath is why the wall of a boxed scratch is not built: the
// scratch's real path is not its plain path under the folder of scratches
// (Spec.Lift), so a link on the way could lead it to a folder of the
// person's. Fixed wording.
var ErrScratchPath = errors.New("wall: the scratch's real path is not its plain path in the runner's folder of scratches (a link is on the way), so no wall was built for it")

// liftable says dir, the scratch, is a folder of root's own whose real path is
// its plain path: lifting srt's guard of git's names there opens nothing of
// the person's (#849: a link above the scratch).
func liftable(root, dir string) bool {
	if !filepath.IsAbs(root) || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || filepath.Dir(dir) != filepath.Clean(root) {
		return false
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != dir {
		return false
	}
	fi, err := os.Lstat(dir)
	return err == nil && fi.IsDir()
}

// ErrInData is why a wall is not built: a folder the turn uses is in
// AgentBus's data folder, which the wall hides whole. Fixed wording.
var ErrInData = errors.New("wall: a folder the turn uses is in AgentBus's data folder, which the wall hides whole")

// ErrOverOwn is why a wall is not built: AgentBus's data folder or its work
// folder is in the folder the turn works in, a home folder say. Hidden is not
// refused: on macOS the turn could still write there. Fixed wording.
var ErrOverOwn = errors.New("wall: the folder the turn works in holds AgentBus's own folders, which the wall cannot keep it from writing: use a folder that does not")

// Writable is the allow-list: what the wall lets the turn write, each by its
// real path. Dir, each of Keep, each of State as it is put in here
// (rootedPaths), and the machine's own (machineWrites: on macOS the Keychain
// lock). Nothing else on the disk is writable.
func (s Spec) Writable() ([]string, error) {
	if err := s.outsideData(); err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, k := range append([]string{s.Dir}, s.Keep...) {
		add(resolved(k))
	}
	for _, p := range rootedPaths(append(append([]Rooted{}, s.State...), machineWrites()...)) {
		add(p)
	}
	return out, nil
}

// writePatterns says srt reads a pattern in allowWrite: on macOS, where it
// becomes a Seatbelt regex. srt 0.0.83 drops one on Linux (stripWriteGlobs).
// A test sets it.
var writePatterns = runtime.GOOS == "darwin"

// Rooted is a write the wall allows outside the turn's own folders: Rel, a
// path below Root. Root is an anchor the person or the OS chose, never a
// folder below one: the person's HOME or a variable's value they set (a
// CLI's state, harness.State), the user cache folder (the Keychain lock).
// The wall trusts Root as it is and refuses the path when any part of Rel
// is a link (rootedPaths), so a link in a folder a turn or anyone else could
// make never widens the list. A root one step down (~/.claude) left that
// step unchecked: a ~/.claude linked to a project made the project
// writable (found in review 2026-12-07, t_e1c5c78e933fcc0e; the same shape
// as a linked ~/.claude/projects, t_7a79a9ab7008917f, and a linked cache,
// t_26311d8de5ddd90d).
type Rooted struct{ Root, Rel string }

// rootedPaths is each of list by its real path, as the wall puts it in: its
// Root resolved, with Rel joined to it as it is. An entry with a link at any
// part of Rel that is there is left out: resolved, the link would put on the
// list whatever it points at (a ~/.claude/projects linked to a project made
// the project writable, found in review 2026-12-07, t_7a79a9ab7008917f),
// and a turn that may write a path may replace it with a link for the next
// turn to follow (the Keychain lock, a Codex database). A part that is not
// there ends the walk: what holds it is not writable, so no turn makes it.
// A last part with "*" in it is a pattern: on macOS it goes in joined to
// its folder; elsewhere it is the regular files it matches on disk now, each
// a plain path (srt drops a pattern there), so a name made later is not
// writable on Linux: the gap is the CLI's, which then fails visibly.
//
// A pattern names files, never a folder. Bound on Linux, a folder is
// writable whole: Codex's .tmp* matched its folder .tmp, which a codex
// outside the wall installs plugins from (reported privately 2026-12-14).
// So a folder, a link or anything else a pattern matches on Linux is left
// out. On macOS srt's pattern matches the name only, never below it, but a
// turn may still rename a matching folder aside and put its own in its
// place: no State pattern may match a name a harness keeps as a folder,
// and harness's TestExpectedIsNotState holds each against every Expected.
func rootedPaths(list []Rooted) []string {
	var out []string
	for _, r := range list {
		p, pattern, ok := r.place()
		switch {
		case !ok:
		case !pattern || writePatterns:
			out = append(out, p)
		default:
			// The one listing of what a pattern matches (allowedWrite).
			found, _ := filepath.Glob(p)
			for _, f := range found {
				if fi, err := os.Lstat(f); err == nil && fi.Mode().IsRegular() {
					out = append(out, f)
				}
			}
		}
	}
	return out
}

// place is where r is on this machine: its Root resolved, with Rel joined to
// it, and whether its last part is a pattern. ok is false for one the wall
// leaves out: no Root, a Rel that leaves it, or a link on the way (for a
// pattern, on the way to its folder).
func (r Rooted) place() (path string, pattern, ok bool) {
	if r.Root == "" || !filepath.IsLocal(r.Rel) {
		return "", false, false
	}
	root := resolved(r.Root)
	pattern = strings.Contains(filepath.Base(r.Rel), "*")
	free := r.Rel
	if pattern {
		free = filepath.Dir(r.Rel)
	}
	return filepath.Join(root, r.Rel), pattern, linkFree(root, free)
}

// allowedWrite is Check's own answer to whether list gives the turn the
// write a, an entry of the settings. It lists no folder, so nothing that
// comes or goes in one between the listing (rootedPaths) and the check
// changes the answer (#506: a codex that ended took its logs_2.sqlite-wal
// with it, a second listing no longer had it, and the turn failed). It takes
// nothing from the listing but the entry itself, and proves of it:
//
//   - it is an entry of list, by its real path, with no link on the way; or,
//     where srt reads no patterns, it is directly in a pattern's folder,
//     its name matches the pattern, and what is there now is a regular file,
//     or nothing. A folder or a link there refuses.
//   - Nothing there is no danger: srt 0.0.83 leaves out a write that is not
//     there (linux-sandbox-utils.js, "Skipping non-existent write path").
//
// A file that matches and is not in the settings, such as one made since the
// listing, needs no check: the list is all the turn may write, so the wall
// refuses writes to it.
func allowedWrite(a string, list []Rooted) bool {
	for _, r := range list {
		p, pattern, ok := r.place()
		if !ok {
			continue
		}
		if !pattern || writePatterns {
			if a == p {
				return true
			}
			continue
		}
		if filepath.Dir(a) != filepath.Dir(p) {
			continue
		}
		if match, _ := filepath.Match(filepath.Base(p), filepath.Base(a)); !match {
			continue
		}
		fi, err := os.Lstat(a)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && fi.Mode().IsRegular()) {
			return true
		}
	}
	return false
}

// linkFree says no part of rel below root is a link, up to the first that
// is not there.
func linkFree(root, rel string) bool {
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			return errors.Is(err, fs.ErrNotExist)
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

// Hidden is what no process in the wall reads: each of Hide, Data whole, and
// each folder of Own whole. Opened reads the turn's own folders in Own back
// again. Every other entry of Own is hidden whatever it is and whenever it
// was made: another session's copy, cache, temp or home made after this wall
// was built is hidden too. (Before, the wall hid each entry on the way to
// the turn's folders as it was on disk when the wall was built, so an entry
// made later was readable.) An Own folder that is itself one of the turn's
// is not hidden.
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
	for _, d := range s.Data {
		add(resolved(d))
	}
	opened, err := s.Opened()
	if err != nil {
		return nil, err
	}
	for _, o := range s.Own {
		if r := resolved(o); !slices.Contains(opened, r) {
			add(r)
		}
	}
	return out, nil
}

// Opened is what the wall reads back inside the folders of Own, which Hidden
// hides whole (srt's allowRead, which wins over a deny around it, never over
// one inside it): Dir, each of Keep and each of Read that is in one, by its
// real path. The way from the Own folder down to each is read without
// following links, and a link on it refuses the wall: a link would open
// where it points.
func (s Spec) Opened() ([]string, error) {
	var out []string
	for _, o := range s.Own {
		root := resolved(o)
		for _, k := range append(append([]string{s.Dir}, s.Keep...), s.Read...) {
			_, in, err := way(o, root, k)
			if err != nil {
				return nil, err
			}
			if r := resolved(k); in && !slices.Contains(out, r) {
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// outsideData is ErrInData when Dir, a folder of Keep or of Read is a folder
// of Data or in one, and ErrOverOwn when a folder of Data or Own is in Dir (a
// turn in the person's folder as it is; a copy never holds one), by the path
// given or its real one.
func (s Spec) outsideData() error {
	for _, d := range append(append([]string{}, s.Data...), s.Own...) {
		if within(abs(d), abs(s.Dir)) || within(resolved(d), resolved(s.Dir)) {
			return ErrOverOwn
		}
	}
	if len(s.Data) == 0 {
		return nil
	}
	var data []string
	for _, d := range s.Data {
		data = append(data, abs(d), resolved(d))
	}
	for _, k := range append(append([]string{s.Dir}, s.Keep...), s.Read...) {
		if under(abs(k), data) || under(resolved(k), data) {
			return ErrInData
		}
	}
	return nil
}

// way is k as it lies in the Own folder o, resolved to root: in is false when
// k is not in it. Each folder from root down to k must be a folder, not a
// link; one that does not exist yet ends the way.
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
			return "", false, ErrWay
		}
	}
	return at, true, nil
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

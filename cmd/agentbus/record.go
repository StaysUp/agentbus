package main

// agentbus record compact and agentbus record swap: the copy-and-swap rewrite
// of a record file (research/2026-12-14-record-storage.md, "A safe procedure
// for the live store"; store/compact.go).
//
// compact writes events.new.db beside the record, checks it against the
// record, and on a pass writes what it checked (events.new.db.verified.json:
// both files' sizes and SHA-256). It never writes the record, but to move its
// WAL into it first. swap is a step of its own: it renames the record to
// events.db.before-compact and the new file into its place, only when both
// files are still what the check recorded. Nothing here removes a file.
//
// Both refuse while a service or runner holds the record's lock, the lock the
// store takes (path+".lock"), and hold it for their whole run, so none starts
// meanwhile.
//
// The runner's record (-runner, events.db in the state folder of the
// runner's own folder, runnerFolder) loses the turns control
// holds whole, by the check control's held route runs (jobs/history.go):
// the turn ran on this runner and ended there (queue.RanOn, read from
// control's jobs.db) and control's record lacks nothing of it (store.Lacks,
// read from control's events.db). The runner's trim also passes over a turn an
// outbox entry or a kept end names, and one with an event with no id; so does
// this. Both of control's files are read only, from control's data folder,
// on the machine where up runs control and its built-in runner both. The
// runner must be stopped, and
// with it agentbus up, which starts its runner again within a second: the
// refusal says so (inUse).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/runner"
	"github.com/staysup/agentbus/store"
)

const recordUsage = `usage: agentbus record compact [-runner [-slot n]] [-floor 2GB]   (write events.new.db beside the record, smaller, and check it against the record;
                                             it stops, and removes what it wrote, before the disk's free space falls under the floor)
       agentbus record swap    [-runner [-slot n]]   (put the checked events.new.db in the record's place; the record stays as events.db.before-compact)
-slot n is the record a runner process left in slots/n of the runner's state folder, while it finished its turns beside the next runner.
Stop the service first (and, with -runner, the runner): both refuse while the record is in use.`

// The files beside the record.
const (
	compactNew     = "events.new.db"
	compactReceipt = "events.new.db.verified.json"
	compactBackup  = "events.db.before-compact"
)

// defaultFloor is the free space compact leaves on the record's disk, for
// the system and the service that starts after it.
const defaultFloor = 2 << 30

// parseSize reads a size such as 2GB, 500MB or 4096 (bytes); units are
// powers of 1024.
func parseSize(v string) (int64, error) {
	units := []struct {
		suffix string
		mult   int64
	}{{"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"B", 1}}
	v = strings.ToUpper(strings.TrimSpace(v))
	mult := int64(1)
	for _, u := range units {
		if n, ok := strings.CutSuffix(v, u.suffix); ok {
			v, mult = strings.TrimSpace(n), u.mult
			break
		}
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || n > (1<<62)/mult {
		return 0, errors.New("not a size")
	}
	return n * mult, nil
}

// recordsRunner says the line asks for the runner's record (-runner): only
// then is the runner's folder worked out.
func recordsRunner(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if f := strings.TrimLeft(a, "-"); a != f && (f == "runner" || strings.HasPrefix(f, "runner=")) {
			return true
		}
	}
	return false
}

// recordPaths are the files of one record.
type recordPaths struct {
	kind              string // control or runner
	home, state       string // control's data folder, the runner's state folder
	dir               string // the record's folder: home, or the runner's slot
	slot              int    // the runner's slot (runner.SlotOf)
	record            string
	fresh, receipt    string
	backup, backupRec string
}

// pathsOf are the files of control's record, in its data folder home, or
// with runnerFile the runner's, in slot n of its state folder state
// (runner.SlotOf: 0 is the state folder itself).
func pathsOf(home, state string, runnerFile bool, n int) recordPaths {
	dir, kind := home, "control"
	if runnerFile {
		dir, kind = runner.SlotOf(state, n).Dir, "runner"
	}
	return recordPaths{kind: kind, home: home, state: state, dir: dir, slot: n, record: filepath.Join(dir, "events.db"),
		fresh: filepath.Join(dir, compactNew), receipt: filepath.Join(dir, compactReceipt),
		backup: filepath.Join(dir, compactBackup), backupRec: filepath.Join(dir, compactBackup+".verified.json")}
}

// fileFact is a file's size and SHA-256, as the receipt keeps it.
type fileFact struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// compactReceiptFile is what a passing check records.
type compactReceiptFile struct {
	Kind     string    `json:"kind"`
	Verified time.Time `json:"verified"`
	Record   fileFact  `json:"record"`
	New      fileFact  `json:"new"`
	Checks   []string  `json:"checks"`
}

// recordEnv is what the command takes from its process, which a test hands
// in its own way: so no test waits on the clock, sends itself a signal, or
// needs a disk that fails.
type recordEnv struct {
	// wait says how to wait for a held lock (lockWait).
	wait lockWait
	// interrupts delivers the signals compact stops on, and exit ends the
	// process after compact removed what it wrote (removePartial).
	interrupts <-chan os.Signal
	exit       func(code int)
	// syncDir flushes a folder's entries to the disk.
	syncDir func(dir string) error
	// free reads a disk's free space, where dir is; floor is the free space
	// compact leaves (-floor).
	free  func(dir string) (int64, error)
	floor int64
	// built, when set, is called once the new file is written, before the
	// check: a test's way to make the check fail.
	built func(fresh string)
}

func runRecord(args []string, home, state string, stdout, stderr io.Writer) int {
	env := recordEnv{wait: lockFor(lockSpell, time.Sleep), exit: os.Exit, syncDir: syncDir, free: store.DiskFree}
	if os.Getenv("AGENTBUS_TEST_RECORD_LOCK") == "hold" {
		// A test across processes holds the lock until it has sent its
		// signal: the wait has no end, so no timing decides the test.
		env.wait = func() bool { time.Sleep(25 * time.Millisecond); return true }
	}
	// Only compact takes the signals, to remove what it wrote before it
	// ends. Every other run keeps their default: a Ctrl-C ends it where it
	// is, so a swap stopped before its rename changes nothing.
	if len(args) > 0 && args[0] == "compact" {
		sigs := make(chan os.Signal, 1)
		signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer signal.Stop(sigs)
		env.interrupts = sigs
	}
	return runRecordWith(args, home, state, stdout, stderr, env)
}

// syncDir flushes a folder's entries (names made, renamed or removed) to
// the disk.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// runRecordWith is runRecord with its process's parts handed in (recordEnv):
// home is control's data folder, state the runner's state folder.
func runRecordWith(args []string, home, state string, stdout, stderr io.Writer, env recordEnv) int {
	if len(args) == 0 || (args[0] != "compact" && args[0] != "swap") {
		fmt.Fprintln(stderr, recordUsage)
		return 2
	}
	fl := flag.NewFlagSet("record "+args[0], flag.ContinueOnError)
	fl.SetOutput(stderr)
	runnerFile := fl.Bool("runner", false, "the runner's record (events.db in the runner's state folder, by AGENTBUS_RUNNER_HOME), not control's; its turns control holds whole are left out")
	slot := fl.Int("slot", 0, "with -runner, the record a runner process left in slots/<n> of the state folder; 0 is the state folder's own")
	floorFlag := "2GB"
	if args[0] == "compact" {
		fl.StringVar(&floorFlag, "floor", floorFlag, "the free space compact leaves on the record's disk, such as 2GB or 500MB: it stops and removes what it wrote before going under it")
	}
	if err := fl.Parse(args[1:]); err != nil || fl.NArg() != 0 {
		fmt.Fprintln(stderr, recordUsage)
		return 2
	}
	if *slot < 0 || (*slot != 0 && !*runnerFile) {
		fmt.Fprintln(stderr, "agentbus record "+args[0]+": -slot names a runner's record: give it with -runner, and a number from 0")
		return 2
	}
	floor, err := parseSize(floorFlag)
	if err != nil {
		fmt.Fprintln(stderr, "agentbus record "+args[0]+": -floor "+floorFlag+" is not a size such as 2GB or 500MB")
		return 2
	}
	env.floor = floor
	p := pathsOf(home, state, *runnerFile, *slot)
	if args[0] == "compact" {
		err = compactRecord(p, stdout, env)
	} else {
		err = swapRecord(p, stdout, env)
	}
	if err != nil {
		fmt.Fprintln(stderr, "agentbus record "+args[0]+": "+err.Error())
		var in interrupted
		if errors.As(err, &in) {
			return 130
		}
		return 1
	}
	return 0
}

// lockSpell is how long lockRecord tries the lock before it refuses: agentbus
// up takes its runner's lock for a moment each second to see whether one runs
// (superviseRunner), and store.Open waits out such a moment the same way.
const lockSpell = 2 * time.Second

// lockWait is called each time lockRecord finds the lock held, and says
// whether to try again; it does the waiting between tries.
type lockWait func() bool

// lockFor tries for spell, sleeping a moment between tries with sleep.
func lockFor(spell time.Duration, sleep func(time.Duration)) lockWait {
	const step = 25 * time.Millisecond
	waited := time.Duration(0)
	return func() bool {
		if waited >= spell {
			return false
		}
		sleep(step)
		waited += step
		return true
	}
}

// inUse is the refusal while a service or runner holds the record.
func inUse(p recordPaths) error {
	if p.kind == "runner" {
		return errors.New("a runner holds this record's lock: stop agentbus up first, since up starts its runner again within a second, then wait for the runner to leave (it does once control stops answering) and run this again")
	}
	return errors.New("a service holds this record's lock: stop agentbus up (or server) first, then run this again")
}

// lockRecord takes the record's lock, the one the store takes, trying again
// while wait says to, or refuses. The returned func releases it.
func lockRecord(p recordPaths, wait lockWait, out io.Writer) (func(), error) {
	if _, err := os.Stat(p.record); err != nil {
		return nil, fmt.Errorf("there is no record at %s", p.record)
	}
	f, err := os.OpenFile(p.record+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("the record's lock file %s cannot be opened", p.record+".lock")
	}
	for said := false; ; said = true {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, fmt.Errorf("the record's lock cannot be taken")
		}
		if !said {
			fmt.Fprintln(out, "the record's lock is held: trying again for a moment")
		}
		if !wait() {
			f.Close()
			return nil, inUse(p)
		}
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// halfSwapped says a swap stopped after its first step: the backup's name
// is a second name for the record's file, the old record, and the new file
// was not renamed in yet.
//
// Both names must be regular files, read without following a link: a
// symlink at the backup's name points at the record's name, not its file,
// so after the rename the old record would have no name (CodeRabbit,
// t_b3e8d691422fb17d).
func halfSwapped(p recordPaths) bool {
	a, err := os.Lstat(p.record)
	if err != nil || !a.Mode().IsRegular() {
		return false
	}
	b, err := os.Lstat(p.backup)
	return err == nil && b.Mode().IsRegular() && os.SameFile(a, b)
}

// halfSwappedState says what the folder holds after a swap stopped after
// its first step, and how to go on.
func halfSwappedState(p recordPaths) string {
	state := fmt.Sprintf("a swap stopped after its first step: %s is a second name for %s, the old record, which is still in place and whole", p.backup, p.record)
	if exists(p.fresh) && exists(p.receipt) {
		return state + fmt.Sprintf("; run agentbus record swap%s to finish it (it checks both files again first)", runnerFlag(p))
	}
	return state + fmt.Sprintf("; the new file or its check is gone, so remove the second name %s (it is the same file as %s, so nothing is lost), and %s and %s if either is left, then run agentbus record compact%s again", p.backup, p.record, p.fresh, p.receipt, runnerFlag(p))
}

// sizeOf is a file's size, -1 when there is none.
func sizeOf(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return fi.Size()
}

// diskUsed is the space the file at path takes off the disk: the blocks it
// holds (st_blocks, in 512-byte units), never more than its length. Not its
// length alone: SQLite can write a high page before lower ones, which
// leaves a hole the length counts and the free space does not, and the
// floor's cap would grant that room twice (Fable t_57b861d966eacd72 P3: up
// to 180 KB in a 10 MB copy). A file that is not there takes nothing; one
// that cannot be read is an error, never 0, so a failed read never passes
// for room.
func diskUsed(path string) (int64, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, errors.New("the new file's size cannot be read")
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return min(st.Blocks*512, fi.Size()), nil
	}
	return fi.Size(), nil
}

// exists says something is at path.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil || !errors.Is(err, os.ErrNotExist)
}

// walClear makes the record's file the whole record: its WAL checkpointed
// into it and empty, and no rollback journal beside it.
func walClear(record string) error {
	if exists(record + "-journal") {
		return fmt.Errorf("%s has a rollback journal beside it: open it with agentbus once, then stop it, and run this again", record)
	}
	if sizeOf(record+"-wal") > 0 {
		if err := store.CheckpointFile(record); err != nil {
			return fmt.Errorf("the record's write-ahead log could not be moved into it")
		}
	}
	if n := sizeOf(record + "-wal"); n > 0 {
		return fmt.Errorf("the record's write-ahead log still holds %d bytes after a checkpoint", n)
	}
	return nil
}

// factOf reads a file's size and SHA-256.
func factOf(path string) (fileFact, error) {
	f, err := os.Open(path)
	if err != nil {
		return fileFact{}, fmt.Errorf("%s cannot be read", path)
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return fileFact{}, fmt.Errorf("%s cannot be read", path)
	}
	return fileFact{Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

func gb(n int64) string { return strconv.FormatFloat(float64(n)/1e9, 'f', 2, 64) + " GB" }

// compactRecord writes and checks the new file.
func compactRecord(p recordPaths, out io.Writer, env recordEnv) error {
	unlock, err := lockRecord(p, env.wait, out)
	if err != nil {
		return err
	}
	defer unlock()
	if halfSwapped(p) {
		return errors.New(halfSwappedState(p))
	}
	// The files a run writes, the same list its cleanup removes: one that is
	// there already is someone else's, and stays.
	for _, f := range partialFiles(p) {
		if exists(f) {
			return fmt.Errorf("%s is there from an earlier run: swap it in (agentbus record swap%s), or move it away to build again", f, runnerFlag(p))
		}
	}
	var earlier []string
	for _, f := range []string{p.backup, p.backupRec} {
		if exists(f) {
			earlier = append(earlier, f)
		}
	}
	if len(earlier) > 0 {
		return fmt.Errorf("%s from an earlier swap: a swap would not replace them, so move each away first", strings.Join(earlier, " and ")+map[bool]string{true: " is there", false: " are there"}[len(earlier) == 1])
	}
	// Room: the floor, measured as the copy writes (store.Room); the
	// estimate is a hint only. Moving the record's write-ahead log into it
	// can grow the record by up to the log's size before the log is
	// emptied, so that much must fit above the floor too.
	dir := filepath.Dir(p.record)
	free, err := env.free(dir)
	if err != nil {
		return fmt.Errorf("the free disk space could not be read")
	}
	wal := max(sizeOf(p.record+"-wal"), 0)
	if free-wal < env.floor {
		if wal > 0 {
			return fmt.Errorf("the record's disk has %s free, and moving the record's write-ahead log (%s) into it could take it under the floor of %s: free some space, or set a lower -floor, and run this again", gb(free), gb(wal), gb(env.floor))
		}
		return fmt.Errorf("the record's disk has %s free, under the floor of %s: free some space, or set a lower -floor, and run this again", gb(free), gb(env.floor))
	}
	if err := walClear(p.record); err != nil {
		return err
	}
	before := sizeOf(p.record)
	fmt.Fprintf(out, "record: %s (%s), %s\n", p.record, p.kind, gb(before))
	if free, err = env.free(dir); err != nil {
		return fmt.Errorf("the free disk space could not be read")
	}
	began := clock.Now()
	if est, err := store.EstimateCompact(p.record); err == nil {
		fmt.Fprintf(out, "disk: %s free; the copy stops, and removes what it wrote, before it leaves less than %s. A guess at its size: %s (%s)\n",
			gb(free), gb(env.floor), gb(est.Bytes), clock.Since(began).Round(time.Millisecond))
	} else {
		fmt.Fprintf(out, "disk: %s free; the copy stops, and removes what it wrote, before it leaves less than %s\n", gb(free), gb(env.floor))
	}

	// From here the new file, its receipt and any file SQLite keeps beside
	// it are this run's: none was there (checked above, under the lock).
	// Whatever stops the run before it is ready removes them, once nothing
	// writes them any more (compactRun).
	run := &compactRun{}
	stop := make(chan struct{})
	defer close(stop)
	if env.interrupts != nil {
		go func() {
			select {
			case <-stop:
			case <-env.interrupts:
				run.interrupt(p, out, env.exit)
			}
		}()
	}
	err = buildAndCheck(p, out, env, before, run)
	if errors.Is(err, store.ErrStopped) || errors.Is(err, errInterrupted) || (err != nil && run.stopped()) {
		return interrupted{removePartial(p)}
	}
	if err != nil {
		return fmt.Errorf("%s; %s", err, removePartial(p))
	}
	return nil
}

// errInterrupted is buildAndCheck finding an interrupt came.
var errInterrupted = errors.New("interrupted")

// interrupted is a compact run an interrupt ended, once what it wrote was
// removed: the command exits 130, as a shell does after Ctrl-C.
type interrupted struct{ removed string }

func (e interrupted) Error() string { return "interrupted; " + e.removed }

// compactRun is where a compact run is, for an interrupt. While it copies,
// an interrupt only marks it: the copy stops at its next chunk (store.Room's
// Stop), and the run removes its files once the writer has stopped. While it
// checks, nothing writes: the interrupt removes the files and ends the
// process, holding mu, which the receipt's write holds too, so no receipt
// can follow the removal. Once ready, an interrupt does nothing.
type compactRun struct {
	mu          sync.Mutex
	phase       int // runCopying, runChecking, runReady
	interrupted bool
}

const (
	runCopying = iota
	runChecking
	runReady
)

func (r *compactRun) stopped() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.interrupted
}

func (r *compactRun) interrupt(p recordPaths, out io.Writer, exit func(int)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.phase == runReady {
		return
	}
	r.interrupted = true
	if r.phase == runCopying {
		fmt.Fprintln(out, "interrupted: the copy stops at its next chunk, then removes what it wrote")
		return
	}
	fmt.Fprintln(out, "interrupted: "+removePartial(p))
	exit(130)
}

// enter moves the run to phase, or says errInterrupted when an interrupt
// came.
func (r *compactRun) enter(phase int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.interrupted {
		return errInterrupted
	}
	r.phase = phase
	return nil
}

// partialFiles are the files a compact run writes: the new file, the files
// SQLite may keep beside it, and the receipt.
func partialFiles(p recordPaths) []string {
	return []string{p.fresh, p.fresh + "-wal", p.fresh + "-shm", p.fresh + "-journal", p.receipt}
}

// removePartial removes the files of partialFiles this run wrote and says
// which went, or which could not.
func removePartial(p recordPaths) string {
	var gone, stuck []string
	for _, f := range partialFiles(p) {
		switch err := os.Remove(f); {
		case err == nil:
			gone = append(gone, f)
		case !errors.Is(err, fs.ErrNotExist):
			stuck = append(stuck, f)
		}
	}
	msg := "this run wrote no file to remove"
	if len(gone) > 0 {
		msg = "removed what this run wrote: " + strings.Join(gone, ", ")
	}
	if len(stuck) > 0 {
		msg += "; could not remove " + strings.Join(stuck, ", ") + ", so remove it before you build again"
	}
	return msg
}

// buildAndCheck writes the new file, checks it, and records the passing
// check: compact's work once the folder is found ready.
func buildAndCheck(p recordPaths, out io.Writer, env recordEnv, before int64, run *compactRun) error {
	var c store.Confirmer
	if p.kind == "runner" {
		oc, closeC, err := offlineConfirmer(p.home, p.state, p.dir)
		if err != nil {
			return err
		}
		defer closeC()
		c = oc
	}

	began := clock.Now()
	room := &store.Room{Floor: env.floor, Stop: run.stopped,
		Free: func() (int64, error) { return env.free(filepath.Dir(p.fresh)) },
		Size: func() (int64, error) { return diskUsed(p.fresh) }}
	res, err := store.CompactIn(p.record, p.fresh, c, room)
	if errors.Is(err, store.ErrFloor) {
		free, _ := env.free(filepath.Dir(p.fresh))
		return fmt.Errorf("stopped before the disk went under its floor of %s (%s free, with the part written): free some space, or set a lower -floor, and run this again", gb(env.floor), gb(free))
	}
	if err != nil {
		// The store's errors name its own files and tables, with SQLite's
		// reason: this tool reads no request, so no header is in them.
		return fmt.Errorf("the new file could not be written: %s", err)
	}
	if err := run.enter(runChecking); err != nil {
		return err
	}
	if env.built != nil {
		env.built(p.fresh)
	}
	took := clock.Since(began)
	after := sizeOf(p.fresh)
	fmt.Fprintf(out, "wrote: %s, %s in %s\n", p.fresh, gb(after), took.Round(time.Millisecond))
	fmt.Fprintf(out, "  calls split: %d, new top pieces: %d; pieces %d -> %d; left out: %v\n",
		res.Split, res.TopPieces, res.PiecesBefore, res.PiecesAfter, res.LeftOut)
	if res.SeqFloor != 0 {
		fmt.Fprintf(out, "  the newest events were left out; the next seq stays after %d\n", res.SeqFloor)
	}
	if c != nil {
		fmt.Fprintf(out, "  turns: %d, confirmed and left out: %d; removed events %d, calls %d, replies %d, call claims %d\n",
			res.Turns, res.Confirmed, res.Removed.Events, res.Removed.Calls, res.Removed.Replies, res.Removed.CallTurns)
		printKept(out, res.Kept)
	}

	began = clock.Now()
	rep, err := store.VerifyCompact(p.record, p.fresh, c)
	if err != nil {
		return fmt.Errorf("the new file could not be checked: %s", err)
	}
	fmt.Fprintf(out, "verify (%s):\n", clock.Since(began).Round(time.Millisecond))
	var lines []string
	for _, ch := range rep.Checks {
		mark := "ok  "
		if !ch.OK {
			mark = "FAIL"
		}
		line := fmt.Sprintf("%s %s: %s", mark, ch.Name, ch.Detail)
		lines = append(lines, line)
		fmt.Fprintln(out, "  "+line)
	}
	fmt.Fprintf(out, "  flaws the old file has, copied the same: %d\n", len(rep.OldFlaws))
	for _, f := range rep.OldFlaws {
		line := "old flaw: " + f.String()
		lines = append(lines, line)
		fmt.Fprintln(out, "    "+line)
	}
	if c != nil {
		fmt.Fprintf(out, "  removed, as the check found it: %d events of %d confirmed turns (of %d), %d calls, %d replies, %d call claims\n",
			rep.Removed.Events, rep.Confirmed, rep.Turns, rep.Removed.Calls, rep.Removed.Replies, rep.Removed.CallTurns)
	}
	if !rep.OK() {
		return errors.New("the check failed, so nothing is ready and nothing was swapped")
	}

	// The new file was written with no sync (store.Compact): it is on the
	// disk before the check that names it is.
	if err := syncFile(p.fresh); err != nil {
		return err
	}
	began = clock.Now()
	recFact, err := factOf(p.record)
	if err != nil {
		return err
	}
	newFact, err := factOf(p.fresh)
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(compactReceiptFile{Kind: p.kind, Verified: time.Now().UTC(), Record: recFact, New: newFact, Checks: lines}, "", "  ")
	// The receipt is written holding the run's lock, after asking whether
	// an interrupt came: one that comes now waits, and then finds the run
	// ready.
	run.mu.Lock()
	if run.interrupted {
		run.mu.Unlock()
		return errInterrupted
	}
	err = writeNew(p.receipt, append(b, '\n'))
	if err == nil {
		run.phase = runReady
	}
	run.mu.Unlock()
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "sizes: before %s, after %s (%.1f%%); hashed both in %s\n", gb(before), gb(after),
		100*float64(after)/float64(max(before, 1)), clock.Since(began).Round(time.Millisecond))
	fmt.Fprintf(out, "ready: the check passed and is recorded in %s. Swap with: agentbus record swap%s\n", p.receipt, runnerFlag(p))
	return nil
}

func runnerFlag(p recordPaths) string {
	switch {
	case p.kind == "runner" && p.slot > 0:
		return " -runner -slot " + strconv.Itoa(p.slot)
	case p.kind == "runner":
		return " -runner"
	}
	return ""
}

func printKept(out io.Writer, kept map[string]int) {
	whys := make([]string, 0, len(kept))
	for w := range kept {
		whys = append(whys, w)
	}
	sort.Strings(whys)
	for _, w := range whys {
		fmt.Fprintf(out, "  kept %d turns: %s\n", kept[w], w)
	}
}

// syncFile flushes a file's bytes to the disk.
func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("%s could not be opened to sync", path)
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		return fmt.Errorf("%s could not be synced to the disk", path)
	}
	return nil
}

// writeNew writes a file that must not exist yet, whole, and syncs it.
func writeNew(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("%s could not be written", path)
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return fmt.Errorf("%s could not be written", path)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("%s could not be written", path)
	}
	return f.Close()
}

// offlineConfirm is the runner's held check, asked of control's files.
type offlineConfirm struct {
	ran      *queue.Ran
	ctl      *store.Store
	runnerID string
	waiting  map[store.TurnRef]bool
}

func (o offlineConfirm) Confirmed(session, turn string, h store.TurnHolding) (bool, string, error) {
	switch {
	case o.waiting[store.TurnRef{Session: session, Turn: turn}]:
		return false, "an outbox entry or a kept end names it", nil
	case h.NoID > 0:
		return false, "an event has no id", nil
	case len(h.Events) == 0:
		return false, "it holds no event to check", nil
	}
	ran, err := o.ran.RanOn(o.runnerID, session, turn)
	if err != nil {
		return false, "", err
	}
	if !ran {
		return false, "control has no ended job of this turn on this runner", nil
	}
	lacking, err := o.ctl.Lacks(session, turn, h)
	if err != nil {
		return false, "", err
	}
	if !lacking.Empty() {
		return false, "control lacks part of it", nil
	}
	return true, "", nil
}

// offlineConfirmer opens control's record and queue in its data folder home
// to read only, and the runner's own files: its identity in its state folder
// state, the machine's, and the outbox and kept ends of its slot's folder
// slot.
func offlineConfirmer(home, state, slot string) (store.Confirmer, func(), error) {
	id, err := runner.StateRunner(filepath.Join(state, runnerState))
	if err != nil {
		return nil, nil, err
	}
	ctlPath := filepath.Join(home, "events.db")
	ctl, err := store.OpenReadOnly(ctlPath)
	if err != nil {
		return nil, nil, fmt.Errorf("control's record %s cannot be read, and the runner's turns are checked against it", ctlPath)
	}
	ran, err := queue.OpenRan(filepath.Join(home, "jobs.db"))
	if err != nil {
		ctl.Close()
		return nil, nil, fmt.Errorf("control's queue %s cannot be read, and the runner's turns are checked against it", filepath.Join(home, "jobs.db"))
	}
	waiting, unreadable := runner.WaitingTurns(filepath.Join(slot, outboxDir), filepath.Join(slot, finishesDir))
	if unreadable > 0 {
		ran.Close()
		ctl.Close()
		return nil, nil, fmt.Errorf("%d of the runner's outbox entries or kept ends cannot be read, so the turns they name are not known: start the runner once to send them, stop it, and run this again", unreadable)
	}
	return offlineConfirm{ran: ran, ctl: ctl, runnerID: id, waiting: waiting}, func() { ran.Close(); ctl.Close() }, nil
}

// swapRecord puts the checked new file in the record's place.
func swapRecord(p recordPaths, out io.Writer, env recordEnv) error {
	unlock, err := lockRecord(p, env.wait, out)
	if err != nil {
		return err
	}
	defer unlock()
	half := halfSwapped(p)
	b, err := os.ReadFile(p.receipt)
	if err != nil {
		if half {
			return errors.New(halfSwappedState(p))
		}
		return fmt.Errorf("no passing check is recorded (%s): run agentbus record compact%s first", p.receipt, runnerFlag(p))
	}
	var rec compactReceiptFile
	if json.Unmarshal(b, &rec) != nil || rec.Kind != p.kind || rec.New.SHA256 == "" || rec.Record.SHA256 == "" {
		return fmt.Errorf("%s is not a check of this record", p.receipt)
	}
	for _, b := range []string{p.backup, p.backupRec} {
		if half && b == p.backup {
			continue // the swap's own first step: it is finished below
		}
		if exists(b) {
			return fmt.Errorf("%s is there already, and a swap never replaces a backup: move it away first", b)
		}
	}
	for _, f := range []string{p.record + "-journal", p.fresh + "-wal", p.fresh + "-journal"} {
		if exists(f) {
			return fmt.Errorf("%s is there: the files are not as checked", f)
		}
	}
	if n := sizeOf(p.record + "-wal"); n > 0 {
		return fmt.Errorf("the record's write-ahead log holds %d bytes: something wrote the record after the check; remove %s and %s, then run agentbus record compact%s again", n, p.fresh, p.receipt, runnerFlag(p))
	}
	// The new file must be the file itself. A symlink there hashes as its
	// target, and the rename would put the link in the record's place: the
	// record would then hang on a file anyone can move (CodeRabbit on the
	// landing, 2026-12-16).
	if fi, err := os.Lstat(p.fresh); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a plain file (a symlink or other link): a swap puts only the checked file itself in place, so put the file at that name, or run agentbus record compact%s again", p.fresh, runnerFlag(p))
	}
	began := clock.Now()
	for _, f := range []struct {
		path string
		want fileFact
		what string
	}{{p.record, rec.Record, "the record"}, {p.fresh, rec.New, "the new file"}} {
		got, err := factOf(f.path)
		if err != nil {
			return err
		}
		if got != f.want {
			if half {
				return fmt.Errorf("a swap stopped after its first step, and %s changed since the check, so it is not finished: %s is a second name for %s, which is in place and whole; remove the second name %s (the same file, so nothing is lost), %s and %s, then run agentbus record compact%s again",
					f.what, p.backup, p.record, p.backup, p.fresh, p.receipt, runnerFlag(p))
			}
			return fmt.Errorf("%s is not the file the check passed (size %d, checked %d): remove %s and %s, then run agentbus record compact%s again", f.what, got.Size, f.want.Size, p.fresh, p.receipt, runnerFlag(p))
		}
	}
	fmt.Fprintf(out, "both files are as checked (%s)\n", clock.Since(began).Round(time.Millisecond))
	// The backup is a second name for the record's file, then the new file
	// is renamed over the record's name: at every moment events.db names a
	// whole record, the old or the new, so a stop between the steps never
	// leaves a start to make an empty one.
	if half {
		// Both files are as checked, and the backup's name already names
		// the old record: only the rename is left.
		fmt.Fprintf(out, "a swap stopped after its first step: finishing it\n")
	} else if err := os.Link(p.record, p.backup); err != nil {
		return fmt.Errorf("the record could not be linked as %s; nothing changed", p.backup)
	}
	// The backup's name is on the disk before the record's name moves: a
	// power loss then never leaves the new record with no name for the old.
	if err := env.syncDir(filepath.Dir(p.record)); err != nil {
		return fmt.Errorf("the folder could not be synced after %s was linked, so the swap stopped before its rename: %s is still the old record, and %s is a second name for it (the same file, so nothing is lost); run agentbus record swap%s again to finish", p.backup, p.record, p.backup, runnerFlag(p))
	}
	if err := os.Rename(p.fresh, p.record); err != nil {
		return fmt.Errorf("the new file could not be renamed into place; the record is unchanged, and %s is a second name for it, which you may remove", p.backup)
	}
	if err := os.Rename(p.receipt, p.backupRec); err != nil {
		fmt.Fprintf(out, "note: %s could not be renamed to %s\n", p.receipt, p.backupRec)
	}
	if err := env.syncDir(filepath.Dir(p.record)); err != nil {
		return fmt.Errorf("the swap is made but not known to be on the disk: %s is the new record and %s is the old one, and the folder could not be synced, so a power loss now may bring back the names as they were before. Run sync, or wait a minute, before you start agentbus up; if after one the disk shows %s again, with %s either gone or naming the same file as %s, run agentbus record swap%s again to finish (it checks both files first)",
			p.record, p.backup, p.fresh, p.backup, p.record, runnerFlag(p))
	}
	fmt.Fprintf(out, "swapped: %s is the new record (%s); the old one is %s (%s), kept until you remove it\n",
		p.record, gb(rec.New.Size), p.backup, gb(rec.Record.Size))
	return nil
}

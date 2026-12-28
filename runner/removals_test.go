package runner

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

const (
	rmWS      = "ws_0123456789abcdef"
	rmSession = "s_0123456789abcdef"
	rmAgent   = "a_0123456789abcdef"
)

// removeJob is a remove job as queue.Take hands it out, decided at seq.
func removeJob(seq int64, d queue.Removal) queue.Job {
	d.Event, d.Seq, d.Why = "evt_0123456789abcdef", seq, "person"
	j := queue.Job{ID: "job_d0d0d0d0d0d0d0d0", Kind: queue.KindRemove, Spec: queue.Spec{Remove: &d}}
	if d.Session != "" {
		j.Spec.Workspace = ids.WorkspaceID(rmWS)
		j.Workspace = &queue.Workspace{Kind: queue.WorkspaceCopy, Space: rmWS}
	}
	return j
}

func archiveJob(seq int64) queue.Job {
	return removeJob(seq, queue.Removal{Session: rmSession, Workspace: rmWS, Copy: true})
}

// turnAt is a turn of the session made at the record's place seq.
func turnAt(seq int64) queue.Job {
	return queue.Job{ID: "job_e0e0e0e0e0e0e0e0", Kind: queue.KindTurn, Session: rmSession, Spec: queue.Spec{Workspace: rmWS, RecordSeq: seq}}
}

func tried(r *Runner, job queue.Job) *attempt {
	return &attempt{r: r, job: job, cancel: make(chan struct{}), stale: make(chan struct{})}
}

// removalRig is a runner that holds the session's home and copy, which a turn
// made at place 5 ran in.
func removalRig(t *testing.T) (r *Runner, home, copy string) {
	t.Helper()
	r, root := storageRunner(t)
	copies := filepath.Join(root, "work", "copies")
	realCopy(t, copies, rmWS, rmWS)
	if err := r.markRan(turnAt(5)); err != nil {
		t.Fatal(err)
	}
	return r, homeOf(t, root, rmSession), filepath.Join(copies, rmWS)
}

func resultOf(t *testing.T, f queue.Finish) queue.Result {
	t.Helper()
	res, err := queue.ReadResult(f.Result)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func isThere(p string) bool { _, err := os.Lstat(p); return err == nil }

// An archive removes the session's home and its workspace's copy, and says
// both with their bytes. Done again it finds nothing, and is no failure.
func TestArchiveRemovesHomeAndCopy(t *testing.T) {
	r, home, copy := removalRig(t)
	f, ok := r.removeWork(context.Background(), tried(r, archiveJob(9)))
	got := resultOf(t, f).Removed
	if !ok || f.Status != queue.Finished || got == nil || !got.Home || !got.Copy || got.HomeBytes == 0 || got.CopyBytes == 0 || got.Kept != "" {
		t.Fatalf("the removal ended %+v %+v", f, got)
	}
	if isThere(home) || isThere(copy) || r.copyExists(keyOf(t, rmWS)) {
		t.Error("the home or the copy is still there")
	}
	f, _ = r.removeWork(context.Background(), tried(r, archiveJob(9)))
	if got := resultOf(t, f).Removed; f.Status != queue.Finished || got.Home || got.Copy {
		t.Errorf("the removal again: %+v %+v", f, got)
	}
}

// An archive whose copy another open session uses takes the home only.
func TestSharedCopyStaysOnTheRunner(t *testing.T) {
	r, home, copy := removalRig(t)
	job := archiveJob(9)
	job.Spec.Remove.Copy, job.Spec.Remove.Shared = false, true
	f, _ := r.removeWork(context.Background(), tried(r, job))
	if got := resultOf(t, f).Removed; f.Status != queue.Finished || !got.Home || got.Copy {
		t.Errorf("the removal ended %+v %+v", f, got)
	}
	if isThere(home) || !isThere(copy) {
		t.Errorf("home there %v, copy there %v; want the copy only", isThere(home), isThere(copy))
	}
}

// An attempt that comes after the session was brought back and ran again
// removes nothing: the turn's place in the record is after the decision.
func TestLateRemovalLeavesASessionThatRanAgain(t *testing.T) {
	r, home, copy := removalRig(t)
	if err := r.markRan(turnAt(12)); err != nil {
		t.Fatal(err)
	}
	// An older turn that ran after it, as the lane may order them, does not
	// move the place back.
	if err := r.markRan(turnAt(11)); err != nil {
		t.Fatal(err)
	}
	f, _ := r.removeWork(context.Background(), tried(r, archiveJob(11)))
	res := resultOf(t, f)
	if f.Status != queue.Finished || res.Removed.Home || res.Removed.Copy || res.Removed.Kept != copyUsedSince+"; "+homeUsedSince || res.CopyGone {
		t.Errorf("the late removal ended %+v %+v", f, res.Removed)
	}
	if !isThere(home) || !isThere(copy) {
		t.Fatal("a late removal took the home or the copy of a session that ran again")
	}
	// The next archive, decided after that turn, takes both.
	if f, _ := r.removeWork(context.Background(), tried(r, archiveJob(13))); f.Status != queue.Finished || isThere(home) || isThere(copy) {
		t.Errorf("the next archive ended %+v, home there %v, copy there %v", f, isThere(home), isThere(copy))
	}
}

// Once markRan says a turn may start, its place is on the disk, whichever flush
// failed before it and was tried again; and a place never has its name before
// its bytes are on the disk. A power cut left it empty, or missing.
func TestATurnThatMayStartHasItsPlaceOnTheDisk(t *testing.T) {
	names := []string{homeOrder(rmSession), copyOrder(keyOf(t, rmWS))}
	for fail := 0; fail <= 8; fail++ { // which flush fails; 0 is none
		r, _ := storageRunner(t)
		folder := r.orderPath("")
		written := map[string]string{} // bytes flushed, by temp file
		named := map[string]string{}   // names flushed, with their bytes
		folderNamed, flushes := false, 0
		r.syncFile = func(f *os.File) error {
			for _, n := range names {
				if b, err := os.ReadFile(r.orderPath(n)); err == nil && string(b) != written[n] {
					t.Errorf("fail %d: %s is named with %q, and the disk has %q", fail, n, b, written[n])
				}
			}
			if flushes++; flushes == fail {
				return errors.New("the disk is away")
			}
			switch f.Name() {
			case filepath.Dir(folder):
				folderNamed = true
			case folder:
				for _, n := range names {
					if isThere(r.orderPath(n)) {
						named[n] = written[n]
					}
				}
			default:
				b, err := os.ReadFile(f.Name())
				if err != nil {
					t.Fatal(err)
				}
				written[strings.TrimSuffix(filepath.Base(f.Name()), ".new")] = string(b)
			}
			return nil
		}
		for _, seq := range []int64{5, 12} {
			before := flushes
			err := r.markRan(turnAt(seq))
			if failed := before < fail && fail <= flushes; failed != (err != nil) {
				t.Errorf("fail %d: turn %d may start with %v", fail, seq, err)
			}
			if err != nil {
				if err := r.markRan(turnAt(seq)); err != nil {
					t.Fatal(err)
				}
			}
			for _, n := range names {
				if want := strconv.FormatInt(seq, 10); !folderNamed || named[n] != want {
					t.Errorf("fail %d: turn %d may start, and the disk has folder %v, %s %q", fail, seq, folderNamed, n, named[n])
				}
			}
		}
	}
}

// A place that cannot be read removes nothing, and says so.
func TestRemovalWithNoReadableOrderRemovesNothing(t *testing.T) {
	r, home, copy := removalRig(t)
	for _, n := range []string{homeOrder(rmSession), copyOrder(keyOf(t, rmWS))} {
		write(t, r.orderPath(n), "not a number")
	}
	f, _ := r.removeWork(context.Background(), tried(r, archiveJob(9)))
	if res := resultOf(t, f); f.Status != queue.Failed || res.Refused != copyOrderUnread+"; "+homeOrderUnread {
		t.Errorf("the removal ended %+v", f)
	}
	if !isThere(home) || !isThere(copy) {
		t.Error("something was removed")
	}
}

// A turn that runs in the copy keeps its home and copy until it ends; then the
// removal that waited takes them. One let go while it waits takes nothing.
func TestRemovalWaitsForTheRunningTurn(t *testing.T) {
	r, home, copy := removalRig(t)
	turn := tried(r, turnAt(5))
	release, ok := r.holdCopy(context.Background(), turn)
	if !ok {
		t.Fatal("the turn could not hold its copy")
	}
	gone := tried(r, archiveJob(9))
	close(gone.stale)
	if _, ok := r.removeWork(context.Background(), gone); ok {
		t.Fatal("a removal control let go of went on")
	}
	waits := tried(r, archiveJob(9))
	done := make(chan queue.Finish, 1)
	go func() { f, _ := r.removeWork(context.Background(), waits); done <- f }()
	testwait.Until(t, "the removal to join the copy's line", func() bool {
		r.copiesMu.Lock()
		defer r.copiesMu.Unlock()
		return len(r.copies[keyOf(t, rmWS)]) == 2
	})
	if !isThere(home) || !isThere(copy) || len(done) != 0 {
		t.Fatal("the removal did not wait for the turn")
	}
	release()
	if f := testwait.Recv(t, "the removal to end", done); f.Status != queue.Finished {
		t.Fatalf("the removal ended %+v", f)
	}
	if isThere(home) || isThere(copy) {
		t.Error("the home or the copy is still there")
	}
}

// A removed agent's home goes with the runner's records of it, once no turn
// uses it. Another agent's stays, and so does a folder there that this runner
// did not make.
func TestAgentHomeRemoval(t *testing.T) {
	r, root := storageRunner(t)
	agents, made := filepath.Join(root, "work", "homes", "agents"), filepath.Join(root, "state", "homes-made", "agents")
	const other, planted = "a_1111111111111111", "a_2222222222222222"
	for _, a := range []string{rmAgent, other} {
		writeN(t, filepath.Join(agents, a, ".claude", "x.json"), 3000)
		writeN(t, filepath.Join(made, a), 1)
		writeN(t, filepath.Join(made, a+".claude.signed-in"), 1)
	}
	writeN(t, filepath.Join(agents, planted, "x"), 1)
	never := make(chan struct{})
	if !r.agentUse.use(context.Background(), never, rmAgent) {
		t.Fatal("the turn could not use its agent's home")
	}
	done := make(chan queue.Finish, 1)
	go func() {
		f, _ := r.removeWork(context.Background(), tried(r, removeJob(9, queue.Removal{Agent: rmAgent})))
		done <- f
	}()
	gone := tried(r, removeJob(9, queue.Removal{Agent: rmAgent}))
	close(gone.stale)
	if _, ok := r.removeWork(context.Background(), gone); ok || !isThere(filepath.Join(agents, rmAgent)) {
		t.Fatal("the home went while a turn uses it")
	}
	r.agentUse.leave(rmAgent)
	f := testwait.Recv(t, "the removal to end", done)
	if got := resultOf(t, f).Removed; f.Status != queue.Finished || !got.Home || got.HomeBytes == 0 {
		t.Errorf("the removal ended %+v %+v", f, got)
	}
	for _, p := range []string{filepath.Join(agents, rmAgent), filepath.Join(made, rmAgent), filepath.Join(made, rmAgent+".claude.signed-in")} {
		if isThere(p) {
			t.Errorf("%s is still there", p)
		}
	}
	r.removeWork(context.Background(), tried(r, removeJob(9, queue.Removal{Agent: planted})))
	for _, p := range []string{filepath.Join(agents, other), filepath.Join(made, other), filepath.Join(made, other+".claude.signed-in"), filepath.Join(agents, planted, "x")} {
		if !isThere(p) {
			t.Errorf("%s was removed", p)
		}
	}
}

// A remove job that names no decision of the record removes nothing.
func TestRemovalNeedsADecision(t *testing.T) {
	r, home, copy := removalRig(t)
	for name, change := range map[string]func(*queue.Job){
		"no removal":       func(j *queue.Job) { j.Spec.Remove = nil },
		"no event":         func(j *queue.Job) { j.Spec.Remove.Event = "" },
		"no place":         func(j *queue.Job) { j.Spec.Remove.Seq = 0 },
		"session or agent": func(j *queue.Job) { j.Spec.Remove.Agent = rmAgent },
	} {
		job := archiveJob(9)
		change(&job)
		if f, ok := r.removeWork(context.Background(), tried(r, job)); !ok || f.Status != queue.Failed {
			t.Errorf("%s: %+v", name, f)
		}
	}
	r.reclaimDisk(context.Background(), candidate{kind: kindRecorded, recorded: &recorded{key: keyOf(t, rmWS), removal: queue.Removal{Session: rmSession, Workspace: rmWS, Copy: true}, done: &removalDone{}}})
	if !isThere(home) || !isThere(copy) {
		t.Error("something was removed without a decision")
	}
}

// A home that cannot be read for its order after the copy went leaves the copy
// told as gone, and each reason said (Agy review, P1).
func TestCopyGoneThoughTheHomeStays(t *testing.T) {
	r, home, copy := removalRig(t)
	write(t, r.orderPath(homeOrder(rmSession)), "not a number")
	f, _ := r.removeWork(context.Background(), tried(r, archiveJob(9)))
	res := resultOf(t, f)
	if f.Status != queue.Failed || !res.CopyGone || !res.Removed.Copy || res.Removed.Home || res.Removed.HomeGone || res.Refused != homeOrderUnread {
		t.Errorf("the removal ended %+v %+v", f, res.Removed)
	}
	if !isThere(home) || isThere(copy) {
		t.Errorf("home there %v, copy there %v; want the home only", isThere(home), isThere(copy))
	}
}

// A removal's copy line is the one its session's turns stand in, whatever its
// own spec names (Agy review, P1): a machine the copy is not on gets none.
func TestRemovalHoldsItsSessionsLine(t *testing.T) {
	job := archiveJob(9)
	job.Spec.Workspace = ""
	if got, want := copyKeyOf(job), copyKeyOf(turnAt(5)); got != want || touchOf(job).copy != want {
		t.Errorf("the removal's line is %q, want the turn's %q", got, want)
	}
	if k := copyKeyOf(removeJob(9, queue.Removal{Agent: rmAgent})); !k.IsZero() {
		t.Errorf("an agent's removal holds the line %q, want none", k)
	}
}

// The bytes of a copy that is a mount, as an overlay is, are its layers', which
// its record holds: what the mount shows is on another filesystem and is not
// counted (Agy review, P2).
func TestCopyBytesLeaveOutAMount(t *testing.T) {
	r, _, copy := removalRig(t)
	writeN(t, filepath.Join(copy, "lower.bin"), 1<<20)
	mount, err := os.Lstat(copy)
	if err != nil {
		t.Fatal(err)
	}
	real := devOf
	devOf = func(fi fs.FileInfo) uint64 {
		if os.SameFile(fi, mount) {
			return 1<<63 + 7
		}
		return real(fi)
	}
	t.Cleanup(func() { devOf = real })
	f, _ := r.removeWork(context.Background(), tried(r, archiveJob(9)))
	if got := resultOf(t, f).Removed; !got.Copy || got.CopyBytes == 0 || got.CopyBytes >= 1<<20 {
		t.Errorf("the removal said %+v, want the record's bytes without what the mount shows", got)
	}
}

// The scratch a removal names goes, whichever session's archive took it, and
// stays while control says another open session works in it, or once a turn made
// after the decision ran there. A later turn finds a scratch again.
func TestScratchRemoval(t *testing.T) {
	const child = "s_fedcba9876543210"
	rig := func(seq int64) (*Runner, string, queue.Job) {
		r, root := storageRunner(t)
		r.cfg.Scratch = filepath.Join(root, "work", "scratch")
		turn := queue.Job{Kind: queue.KindTurn, Session: child, Spec: queue.Spec{Workspace: rmSession, Scratch: rmSession, RecordSeq: seq}}
		if res := r.useScratch(tried(r, turn)); res != nil {
			t.Fatalf("no scratch: %+v", res)
		}
		if err := r.markRan(turn); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(r.cfg.Scratch, rmSession)
		writeN(t, filepath.Join(dir, "f"), 5000)
		job := removeJob(9, queue.Removal{Session: child, Workspace: rmSession, Scratch: rmSession})
		job.Workspace = nil
		return r, dir, job
	}
	r, dir, job := rig(5)
	f, _ := r.removeWork(context.Background(), tried(r, job))
	if got := resultOf(t, f).Removed; f.Status != queue.Finished || !got.Scratch || got.ScratchBytes == 0 || isThere(dir) {
		t.Errorf("the last session's archive: %+v %+v, there %v", f, got, isThere(dir))
	}
	if res := r.useScratch(tried(r, queue.Job{Kind: queue.KindTurn, Session: child, Spec: queue.Spec{Scratch: rmSession}})); res != nil || !isThere(dir) {
		t.Errorf("a session brought back has no scratch to run in: %+v", res)
	}
	r, dir, job = rig(5)
	job.Spec.Remove.Shared = true
	f, _ = r.removeWork(context.Background(), tried(r, job))
	if got := resultOf(t, f).Removed; f.Status != queue.Finished || got.Scratch || !isThere(filepath.Join(dir, "f")) {
		t.Errorf("a shared scratch: %+v %+v", f, got)
	}
	r, dir, job = rig(12)
	f, _ = r.removeWork(context.Background(), tried(r, job))
	if got := resultOf(t, f).Removed; got.Scratch || got.Kept == "" || !isThere(filepath.Join(dir, "f")) {
		t.Errorf("a scratch used since: %+v %+v", f, got)
	}
}

// A turn refused at its setup leaves no empty scratch, since its session may go
// to another machine. One that holds a file stays.
func TestARefusedTurnLeavesNoEmptyScratch(t *testing.T) {
	r, root := storageRunner(t)
	r.cfg.Scratch = filepath.Join(root, "work", "scratch")
	at := tried(r, queue.Job{Kind: queue.KindTurn, Session: rmSession, Spec: queue.Spec{Workspace: rmSession, Scratch: rmSession}})
	dir := filepath.Join(r.cfg.Scratch, rmSession)
	for _, holds := range []bool{false, true} {
		if res := r.useScratch(at); res != nil {
			t.Fatalf("no scratch: %+v", res)
		}
		if holds {
			writeN(t, filepath.Join(dir, "f"), 10)
		}
		r.dropEmptyScratch(at)
		if isThere(dir) != holds {
			t.Errorf("holds a file %v: there %v", holds, isThere(dir))
		}
	}
	// A file in its place is refused, and stays.
	const other = "s_fedcba9876543210"
	at = tried(r, queue.Job{Kind: queue.KindTurn, Session: other, Spec: queue.Spec{Workspace: other, Scratch: other}})
	file := filepath.Join(r.cfg.Scratch, other)
	writeN(t, file, 10)
	if res := r.useScratch(at); res == nil || res.Refused != scratchNotOurs {
		t.Fatalf("a file as scratch: %+v", res)
	}
	r.dropEmptyScratch(at)
	if !isThere(file) {
		t.Error("the refused turn removed the file")
	}
}

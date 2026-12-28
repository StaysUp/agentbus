package runner

// Remove jobs: what an archived session, or an agent the person removed, holds
// on this machine goes (queue/remove.go). Control decided it, by an event of
// its record the job names; this runner never decides one. The removal itself
// is reclaimDisk's, as every removal of the runner's is (reclaimRecorded).
//
// The order is the record's. Every turn carries the record's place it was made
// at (queue.Spec.RecordSeq), and markRan keeps the latest that ran in each home
// and copy here, before the turn starts. A removal decided at an earlier place
// than that removes nothing, so an attempt that comes late, or twice, never
// takes what a session brought back since is using. No clock is read.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/workspace"
)

// orderFolder is the folder in the runner's state that keeps, by session home
// ("s.<session>") and by copy ("c.<key>"), the record's place of the latest
// turn that ran there.
const orderFolder = "record-order"

// orderPath is the file of name in orderFolder, or "" when the runner keeps no
// state folder.
func (r *Runner) orderPath(name string) string {
	if s := r.cfg.Storage; s != nil && s.State != "" {
		return filepath.Join(s.State, orderFolder, name)
	}
	return ""
}

func homeOrder(session string) string        { return "s." + session }
func copyOrder(key workspace.CopyKey) string { return "c." + key.String() }

// ranAt is the record's place of the latest turn that ran in name's home or
// copy: 0 when none did, or only turns of a control or a runner before 0.7.2.
func (r *Runner) ranAt(name string) (int64, error) {
	p := r.orderPath(name)
	if p == "" {
		return 0, errors.New("runner: no state folder")
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
}

// markRan keeps turn job's place in the record for the session's home and the
// copy it runs in, before it starts. The turn holds the copy's line, and so
// does whatever removes either.
func (r *Runner) markRan(job queue.Job) error {
	if job.Spec.RecordSeq == 0 || r.orderPath("") == "" {
		return nil
	}
	var names []string
	session := job.Session
	if session == "" {
		session = string(job.Spec.Session)
	}
	if run.SessionShape.MatchString(session) {
		names = append(names, homeOrder(session))
	}
	if key := copyKeyOf(job); key.Named() {
		names = append(names, copyOrder(key))
	}
	if len(names) == 0 {
		return nil
	}
	folder := r.orderPath("")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	for _, n := range names {
		was, err := r.ranAt(n)
		if err == nil && was >= job.Spec.RecordSeq {
			continue // the lane runs the person's turns ahead of others
		}
		p := r.orderPath(n)
		// On the disk before it takes its name: a power cut after the rename left
		// an empty file, and every removal of what it names was refused.
		if err := r.writeSynced(p+".new", []byte(strconv.FormatInt(job.Spec.RecordSeq, 10))); err != nil {
			return err
		}
		if err := os.Rename(p+".new", p); err != nil {
			return err
		}
	}
	// The names too, before the turn starts: with none, ranAt says no turn ran,
	// and a removal decided before this turn would take its work. Also when
	// nothing was written above: the attempt that wrote it may have failed here.
	if err := r.syncFolder(folder); err != nil {
		return err
	}
	return r.syncFolder(filepath.Dir(folder))
}

// writeSynced writes b to p, 0600, and flushes it to the disk.
func (r *Runner) writeSynced(p string, b []byte) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = r.sync(f)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// syncFolder flushes a folder's entries (names made or renamed) to the disk.
func (r *Runner) syncFolder(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return r.sync(d)
}

func (r *Runner) sync(f *os.File) error {
	if r.syncFile != nil {
		return r.syncFile(f)
	}
	return f.Sync()
}

// notMarked is why a turn did not start: its place could not be written, so a
// removal could not be told from one decided after it.
const notMarked = "this runner could not write to its state folder, so the turn did not start. Check that its disk has room and that the folder may be written, and send the turn again"

// agentUse counts the turns running in each agent's own home on this runner,
// and lets a removal of a home wait until none does.
type agentUse struct {
	mu sync.Mutex
	n  map[ids.AgentID]int
	// free is closed when the home's last turn ends, or its removal does.
	free map[ids.AgentID]chan struct{}
}

// removing is agentUse's count of a home that is being removed.
const removing = -1

// take changes agent's count when may says it can, waiting for the home to be
// free otherwise; it says false when stop closed or ctx ended first.
func (u *agentUse) take(ctx context.Context, stop <-chan struct{}, agent ids.AgentID, may func(n int) (int, bool)) bool {
	for {
		u.mu.Lock()
		if u.n == nil {
			u.n, u.free = map[ids.AgentID]int{}, map[ids.AgentID]chan struct{}{}
		}
		if n, ok := may(u.n[agent]); ok {
			if u.free[agent] == nil {
				u.free[agent] = make(chan struct{})
			}
			u.n[agent] = n
			u.mu.Unlock()
			return true
		}
		free := u.free[agent]
		u.mu.Unlock()
		select {
		case <-free:
		case <-stop:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// leave ends one use of agent's home, a turn's or a removal's.
func (u *agentUse) leave(agent ids.AgentID) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.n[agent]--; u.n[agent] <= 0 {
		close(u.free[agent])
		delete(u.n, agent)
		delete(u.free, agent)
	}
}

// use is a turn's use of agent's home, until leave.
func (u *agentUse) use(ctx context.Context, stop <-chan struct{}, agent ids.AgentID) bool {
	return u.take(ctx, stop, agent, func(n int) (int, bool) { return n + 1, n != removing })
}

// remove is a removal's hold of agent's home once no turn uses it, until leave.
func (u *agentUse) remove(ctx context.Context, stop <-chan struct{}, agent ids.AgentID) bool {
	return u.take(ctx, stop, agent, func(n int) (int, bool) { return removing, n == 0 })
}

// recorded is a removal control recorded, for reclaimDisk: the decision, the
// workspace's copy as control knows it, and the attempt's own stop. done is
// what reclaimDisk did of it.
type recorded struct {
	removal queue.Removal
	copy    queue.Workspace
	key     workspace.CopyKey // the copy's line, empty for an agent's
	stale   <-chan struct{}
	done    *removalDone
}

// removalDone is what became of a recorded removal: what went, and why
// something could not (fixed wording). left: it was let go before it began,
// since the attempt is no longer current or the runner stops.
type removalDone struct {
	files queue.RemovedFiles
	// copyGone: the workspace has no copy here any more (Result.CopyGone).
	copyGone bool
	failed   string
	left     bool
}

// fail and keep add why the copy or the home could not go, or stays: each is
// said, and neither hides the other's.
func (d *removalDone) fail(why string) { d.failed = joinWhy(d.failed, why) }
func (d *removalDone) keep(why string) { d.files.Kept = joinWhy(d.files.Kept, why) }

func joinWhy(was, why string) string {
	if was == "" {
		return why
	}
	return was + "; " + why
}

// removeWork does a remove job. ok is false when it was let go: control hands
// the job out again.
func (r *Runner) removeWork(ctx context.Context, at *attempt) (f queue.Finish, ok bool) {
	d := at.job.Spec.Remove
	if d == nil || d.Event == "" || d.Seq <= 0 || (d.Session == "") == (d.Agent == "") {
		return queue.Finish{Status: queue.Failed, Reason: queue.ReasonSetup,
			Result: mustJSON(queue.Result{Refused: "the job names no decision of the record, so nothing was removed", Status: http.StatusBadRequest})}, true
	}
	w := queue.Workspace{Kind: queue.WorkspaceCopy, Space: string(d.Workspace)}
	if at.job.Workspace != nil {
		w = *at.job.Workspace
	}
	var done removalDone
	r.reclaimDisk(ctx, candidate{kind: kindRecorded, why: d.Why, recorded: &recorded{removal: *d, copy: w, key: copyKeyOf(at.job), stale: at.stale, done: &done}})
	if done.left {
		return queue.Finish{}, false
	}
	// The report's list of agent homes shows the removal (homelogins.go).
	if d.Agent != "" && r.homeKick != nil {
		select {
		case r.homeKick <- struct{}{}:
		default:
		}
	}
	res := queue.Result{Removed: &done.files, CopyGone: done.copyGone}
	if done.failed == "" {
		return queue.Finish{Status: queue.Finished, Result: mustJSON(res)}, true
	}
	res.Refused, res.Status = done.failed, http.StatusInternalServerError
	return queue.Finish{Status: queue.Failed, Reason: queue.ReasonSetup, Result: json.RawMessage(mustJSON(res))}, true
}

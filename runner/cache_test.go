package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/runner/owndirs"
)

const (
	cacheKey  = "key_0123456789abcdef"
	otherKey  = "key_fedcba9876543210"
	thirdKey  = "key_1111111111111111"
	buildFile = "go-build/ab/out"
)

// cacheRunner is a storageRunner that keeps agents' caches, with a build in
// the cache of each of keys, last used at at.
func cacheRunner(t *testing.T, at time.Time, keys ...string) *Runner {
	t.Helper()
	r, root := storageRunner(t)
	r.cfg.Caches = filepath.Join(root, "work", "caches")
	for _, k := range keys {
		writeN(t, r.built(k), 5000)
		ageAll(t, at, filepath.Join(r.cfg.Caches, k))
	}
	return r
}

func (r *Runner) built(key string) string { return filepath.Join(r.cfg.Caches, key, buildFile) }

// With room on the disk, an agent's cache idle for a day goes, and one used
// within the day stays.
func TestTidyClearsAnIdleAgentCache(t *testing.T) {
	now := time.Now()
	r := cacheRunner(t, now.Add(-25*time.Hour), cacheKey, otherKey)
	r.cfg.Storage.TestFree = plentyFree
	ageAll(t, now.Add(-23*time.Hour), filepath.Join(r.cfg.Caches, otherKey))
	r.tidy(context.Background(), now)
	if isThere(filepath.Join(r.cfg.Caches, cacheKey)) {
		t.Error("the idle cache is still there")
	}
	if !isThere(r.built(otherKey)) {
		t.Error("a cache used within the day went")
	}
	if r.disk.freedOf(queue.StorageCaches) < 5000 {
		t.Errorf("freed %d, want the cache's bytes", r.disk.freedOf(queue.StorageCaches))
	}
}

// The facts are read again as a cache is about to go: one used since it was
// picked stays.
func TestAgentCacheUsedSinceItWasPicked(t *testing.T) {
	r := cacheRunner(t, time.Now().Add(-25*time.Hour), cacheKey)
	r.cfg.Storage.TestFree = plentyFree
	ageAll(t, time.Now(), filepath.Join(r.cfg.Caches, cacheKey))
	for _, why := range []string{whyIdle, whyTight, whyAge} {
		if _, ok := r.reclaimDisk(context.Background(), candidate{kind: queue.StorageCaches, why: why, cache: cacheKey}); ok || !isThere(r.built(cacheKey)) {
			t.Errorf("%s: a cache used just now, with room on the disk, went", why)
		}
	}
}

// On a tight disk the caches go least recently used first.
func TestMakeRoomClearsAgentCaches(t *testing.T) {
	now := time.Now()
	r := cacheRunner(t, now, cacheKey, otherKey, thirdKey)
	ageAll(t, now.Add(-3*time.Hour), filepath.Join(r.cfg.Caches, cacheKey))
	ageAll(t, now.Add(-2*time.Hour), filepath.Join(r.cfg.Caches, otherKey))
	ageAll(t, now.Add(-time.Hour), filepath.Join(r.cfg.Caches, thirdKey))
	var order []string
	r.cfg.Logf = func(f string, a ...any) {
		line := fmt.Sprintf(f, a...)
		if strings.HasPrefix(line, "runner.disk_cleared kind="+queue.StorageCaches+" ") {
			order = append(order, strings.Fields(line)[2])
		}
	}
	r.makeRoom(context.Background(), r.readDisk())
	want := []string{"cache=" + cacheKey, "cache=" + otherKey, "cache=" + thirdKey}
	if len(order) < 2 || !slices.Equal(order, want[:len(order)]) {
		t.Errorf("cleared %v, want the first of %v", order, want)
	}
}

// The report counts the agents' caches as caches, and a name in their folder
// that is none as unrecorded, which stays.
func TestStorageCountsAgentCaches(t *testing.T) {
	r := cacheRunner(t, time.Now().Add(-25*time.Hour), cacheKey, otherKey)
	r.cfg.Storage.TestFree = plentyFree
	stray := filepath.Join(r.cfg.Caches, "notes.txt")
	writeN(t, stray, 5000)
	rep := r.measureStorage(time.Now())
	if c := kindOf(t, rep, queue.StorageCaches); c.Bytes < 10000 {
		t.Errorf("caches %+v, want both agents'", c)
	}
	if c := kindOf(t, rep, queue.StorageUnrecorded); count(c) != 1 {
		t.Errorf("unrecorded %+v, want the stray file", c)
	}
	r.tidy(context.Background(), time.Now())
	rep = r.measureStorage(time.Now())
	r.disk.fill(rep, r.readDisk(), t.Logf)
	if c := kindOf(t, rep, queue.StorageCaches); c.Bytes != 0 || c.Freed < 10000 {
		t.Errorf("caches after the clear %+v, want none and their bytes freed", c)
	}
	if !isThere(stray) {
		t.Error("the stray file went")
	}
}

// A removed agent's cache goes, whether or not the agent had a home of its
// own. Another agent's stays, and the read-only folders a module cache holds
// are no obstacle.
func TestRemovedAgentsCacheGoes(t *testing.T) {
	r := cacheRunner(t, time.Now(), cacheKey, otherKey)
	mod := filepath.Join(r.cfg.Caches, cacheKey, "gopath", "pkg", "mod", "m@v1")
	writeN(t, filepath.Join(mod, "m.go"), 10)
	if err := os.Chmod(mod, 0o500); err != nil {
		t.Fatal(err)
	}
	remove := queue.Removal{Agent: rmAgent, Key: cacheKey}
	if f, _ := r.removeWork(context.Background(), tried(r, removeJob(9, remove))); f.Status != queue.Finished {
		t.Errorf("the removal ended %+v", f)
	}
	if isThere(filepath.Join(r.cfg.Caches, cacheKey)) {
		t.Error("the removed agent's cache is still there")
	}
	if !isThere(r.built(otherKey)) {
		t.Error("another agent's cache went")
	}
}

// Only a real folder named by an id is an agent's cache: a link there is
// neither listed, nor followed, nor removed.
func TestAgentCacheIsNoLink(t *testing.T) {
	r := cacheRunner(t, time.Now(), cacheKey)
	outside := t.TempDir()
	writeN(t, filepath.Join(outside, "work.txt"), 10)
	link := filepath.Join(r.cfg.Caches, otherKey)
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if got := owndirs.AgentCaches(r.cfg.Caches); !slices.Equal(got, []string{cacheKey}) {
		t.Errorf("caches %v, want the real one", got)
	}
	if err := owndirs.ClearAgentCache(r.cfg.Caches, otherKey); err == nil {
		t.Error("a link was cleared as a cache")
	}
	if !isThere(filepath.Join(outside, "work.txt")) || !isThere(link) {
		t.Error("what the link names, or the link, went")
	}
}

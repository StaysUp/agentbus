package runner

// Each agent's build and package cache on this machine (#848): one folder,
// <Config.Caches>/<key> (owndirs.AgentCacheDir), that every turn of the agent
// in the box used before 0.8. No turn uses one now: a turn with no box has the
// account's own caches. What is here clears those an older runner left.
//
// It is named by the key those turns acted with (queue.Spec.AgentKey), never by the
// agent the job named: a command an agent hands over runs as no agent
// (queue/box.go) and acts with that agent's key, so it shared its agent's cache
// and no other's.
//
// When a cache was last used is its folder's own change time, which a runner
// before 0.8 set as each turn with it ended. Kept for 0.8 only, so the
// space comes back (up to 1.3 GB a cache): the next release removes this file.

import (
	"os"
	"path/filepath"
	"time"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/runner/owndirs"
)

// cacheNotGone is why a removed agent's cache could not go. Fixed wording.
const cacheNotGone = "the agent's build cache could not be removed whole"

// cacheUsedAt is when key's cache was last used; the zero time when there is
// none.
func (r *Runner) cacheUsedAt(key string) time.Time {
	if fi, err := os.Lstat(filepath.Join(r.cfg.Caches, key)); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}

// reclaimCache is reclaimDisk of an agent's cache: under the tight mark, or
// idle for cacheIdle.
func (r *Runner) reclaimCache(c candidate) (int64, bool) {
	key := c.cache
	name := "cache=" + key
	switch {
	case c.why == whyTight && !r.underTarget():
		r.diskKept(c, name, "the disk is back above its target")
		return 0, false
	case c.why == whyIdle && clock.Now().Sub(r.cacheUsedAt(key)) < cacheIdle:
		r.diskKept(c, name, "the cache was used within the day")
		return 0, false
	case c.why != whyTight && c.why != whyIdle:
		return 0, false
	}
	n, err := r.clearCache(key)
	if err != nil {
		r.cfg.Logf("runner.disk_clear kind=%s %s why=%s failed=%q", c.kind, name, c.why, "it could not be removed")
		return 0, false
	}
	r.cfg.Logf("runner.disk_cleared kind=%s %s bytes=%d why=%s", c.kind, name, n, c.why)
	return n, true
}

// clearCache removes key's cache and answers its bytes.
func (r *Runner) clearCache(key string) (int64, error) {
	_, dev := r.workDisk()
	n, _ := diskBytes(owndirs.AgentCacheDir(r.cfg.Caches, key), dev)
	if err := owndirs.ClearAgentCache(r.cfg.Caches, key); err != nil {
		return 0, err
	}
	m := &r.meter
	m.mu.Lock()
	m.markDirty(key)
	m.mu.Unlock()
	return n, nil
}

// reclaimAgentCache removes the cache of the agent recorded removal d names.
func (r *Runner) reclaimAgentCache(d *recorded) {
	key := d.removal.Key
	if owndirs.AgentCacheDir(r.cfg.Caches, key) == "" {
		return
	}
	n, err := r.clearCache(key)
	switch {
	case err != nil:
		d.done.fail(cacheNotGone)
	case n > 0:
		r.cfg.Logf("runner.disk_cleared kind=%s cache=%s agent=%s bytes=%d why=%s", queue.StorageCaches, key, d.removal.Agent, n, d.removal.Why)
	}
}

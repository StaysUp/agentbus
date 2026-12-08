package queue

import (
	"path/filepath"
	"sort"
	"testing"
)

// Decision 1 (0.6.14): every job that ends gets an end number, counting up in
// the order jobs end, in the transaction that ends it, whatever path ends it.
// Ends at one clock reading still get distinct, ordered numbers: a timestamp
// ties, the counter does not.
func TestEndNumbersCountUpInEndOrder(t *testing.T) {
	q, _ := open(t) // the test clock does not move: every end has one time
	r := runner(t, q, 5)
	finished := job(t, q, "")
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Fatal(err)
	}
	cancelled := job(t, q, "")
	if _, err := q.Cancel(DefaultTeam, cancelled.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.End(r.ID, a.ID, a.Number, Finish{Status: Failed}); err != nil {
		t.Fatal(err)
	}
	running := job(t, q, "")
	var seqs []int64
	for _, id := range []string{cancelled.ID, finished.ID} {
		j, err := q.Get(DefaultTeam, id)
		if err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, j.EndSeq)
	}
	if seqs[0] < 1 || seqs[1] != seqs[0]+1 {
		t.Fatalf("end numbers %v: want the cancel's, then the end's, one apart", seqs)
	}
	if j, err := q.Get(DefaultTeam, running.ID); err != nil || j.EndSeq != 0 {
		t.Fatalf("a job not ended has end number %d (%v)", j.EndSeq, err)
	}
	// Ending again (a repeated finish) keeps the number.
	if _, err := q.End(r.ID, a.ID, a.Number, Finish{Status: Failed}); err != nil {
		t.Fatal(err)
	}
	if j, _ := q.Get(DefaultTeam, finished.ID); j.EndSeq != seqs[1] {
		t.Fatalf("a repeated end moved the number from %d to %d", seqs[1], j.EndSeq)
	}
}

// A queue from before 0.6.14 has ended jobs with no end number, and taken
// jobs with no start number: the upgrade gives them theirs (ends in the order
// they ended, then by id), and later ones count on from there.
func TestEndNumbersFilledOnUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.db")
	q, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for range 3 {
		j := job(t, q, "")
		if _, err := q.Cancel(DefaultTeam, j.ID); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, j.ID)
	}
	sort.Strings(ids)
	// Jobs a runner took before the upgrade get start numbers too, each its
	// own, in the order they were taken.
	r := runner(t, q, 2)
	taken := job(t, q, "")
	take(t, q, r)
	taken2 := job(t, q, "")
	take(t, q, r)
	for id, at := range map[string]int64{taken.ID: 100, taken2.ID: 200} {
		if _, err := q.db.Exec(`UPDATE attempts SET taken = ? WHERE job = ?`, at, id); err != nil {
			t.Fatal(err)
		}
	}
	// By id the order is ids[0], ids[1], ids[2]; by end it is ids[2] first,
	// then ids[0] and ids[1] at one time (tied, so by id).
	for i, ended := range []int64{200, 200, 100} {
		if _, err := q.db.Exec(`UPDATE jobs SET ended = ? WHERE id = ?`, ended, ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{`DROP TRIGGER jobs_end_n_on_update`, `DROP TRIGGER jobs_end_n_on_insert`,
		`DROP TRIGGER jobs_start_n`, `DROP INDEX jobs_end_seq`, `DROP INDEX jobs_start_seq`, `DROP INDEX jobs_session_start`,
		`DROP INDEX jobs_session_end`, `ALTER TABLE jobs DROP COLUMN end_seq`, `ALTER TABLE jobs DROP COLUMN start_seq`} {
		if _, err := q.db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	q.Close()
	q, err = Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	got := map[string]int64{}
	for _, id := range ids {
		j, err := q.Get(DefaultTeam, id)
		if err != nil {
			t.Fatal(err)
		}
		got[id] = j.EndSeq
	}
	if got[ids[2]] != 1 || got[ids[0]] != 2 || got[ids[1]] != 3 {
		t.Fatalf("filled end numbers %v: want %s 1, then %s 2 and %s 3", got, ids[2], ids[0], ids[1])
	}
	if j, _ := q.Get(DefaultTeam, taken.ID); j.StartSeq != 1 || j.EndSeq != 0 {
		t.Fatalf("the taken job after the upgrade: start %d end %d, want start 1, no end", j.StartSeq, j.EndSeq)
	}
	if j, _ := q.Get(DefaultTeam, taken2.ID); j.StartSeq != 2 {
		t.Fatalf("the second taken job after the upgrade: start %d, want 2", j.StartSeq)
	}
	next := job(t, q, "")
	if _, err := q.Cancel(DefaultTeam, next.ID); err != nil {
		t.Fatal(err)
	}
	if j, _ := q.Get(DefaultTeam, next.ID); j.EndSeq != 4 {
		t.Fatalf("the next end after the upgrade: %d, want 4", j.EndSeq)
	}
}

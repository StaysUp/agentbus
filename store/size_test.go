package store

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
)

// The record's size says what its file takes, what of it is in use, how
// fast that grows from a sample kept once a day (a week of them), and the
// free disk beside it; under 8 GB free it warns, naming the free space and
// the data folder (2026-12-14).
func TestRecordSize(t *testing.T) {
	dir := t.TempDir()
	s := open(t, filepath.Join(dir, "events.db"))
	free := int64(100e9)
	s.freeDisk = func(string) (int64, error) { return free, nil }
	t0 := time.Unix(1793858039, 0).UTC()
	first, err := s.Size(t0)
	if err != nil {
		t.Fatal(err)
	}
	if first.FileBytes <= 0 || first.UsedBytes <= 0 || first.FreeDiskBytes != free || first.LowDisk || first.Warning != "" ||
		first.GrowthPerDay != nil || first.MeasuredSince == nil || !first.MeasuredSince.Equal(t0) {
		t.Fatalf("a new record: %+v", first)
	}
	if abs, _ := filepath.Abs(dir); first.DataFolder != abs {
		t.Errorf("data folder %q, want %q", first.DataFolder, abs)
	}
	// Grow it, and read it two hours on: growth is a day's worth.
	// Text of no pattern: the record keeps a repeated letter in a few bytes.
	for i := range 3 {
		msg, _ := json.Marshal(map[string]string{"role": "user", "content": noise(i, 2<<20)})
		if err := s.KeepCall(body.Call{Exchange: fmt.Sprint("x-", i), Session: "s1", Vendor: "anthropic", Time: t0,
			Request: body.Request{Top: json.RawMessage(`{}`), Pieces: []body.Piece{{Kind: body.Message, Label: "user", JSON: msg}}}}); err != nil {
			t.Fatal(err)
		}
	}
	later, err := s.Size(t0.Add(2 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := (later.UsedBytes - first.UsedBytes) * 12
	if later.GrowthPerDay == nil || *later.GrowthPerDay != want || *later.GrowthPerDay < 36<<20 || !later.MeasuredSince.Equal(t0) {
		t.Errorf("growth %v, want %d", later.GrowthPerDay, want)
	}
	// One sample a day, a week of them kept.
	for d := 1; d <= 10; d++ {
		if _, err := s.Size(t0.Add(time.Duration(d) * 24 * time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	samples, err := s.sizeSamples()
	if err != nil || len(samples) != sizeSamples || !samples[len(samples)-1].at.Equal(t0.Add(240*time.Hour)) {
		t.Errorf("samples %v %v", samples, err)
	}
	// Low disk: the warning names the free space and the data folder.
	free = 3e9
	low, err := s.Size(t0.Add(241 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !low.LowDisk || !strings.Contains(low.Warning, "3.0 GB") || !strings.Contains(low.Warning, low.DataFolder) {
		t.Errorf("low disk: %v %q", low.LowDisk, low.Warning)
	}
	// A sample that cannot be written, as on a full disk, still gives the
	// report and its warning, and leaves the samples kept as they were
	// (CodeRabbit, 2026-12-14).
	s.mu.Lock()
	_, err = s.w.Exec(`PRAGMA query_only = 1`)
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	full, err := s.Size(t0.Add(300 * time.Hour))
	s.mu.Lock()
	_, _ = s.w.Exec(`PRAGMA query_only = 0`)
	s.mu.Unlock()
	if err != nil || !full.LowDisk || full.Warning == "" || full.GrowthPerDay == nil {
		t.Errorf("with the sample refused: %+v %v", full, err)
	}
	if after, _ := s.sizeSamples(); fmt.Sprint(after) != fmt.Sprint(samples) {
		t.Errorf("samples %v after a refused write, want %v", after, samples)
	}
	// A store opened read-only reports none.
	ro, err := OpenReadOnly(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if _, err := ro.Size(t0); err != ErrNoSize {
		t.Errorf("read-only: %v", err)
	}
}

package jobs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/workspace"
)

// A runner reads the blobs of its own jobs, single and in packs, for a while
// after its attempt ends; another runner's job's blob, and a blob no job
// names, get 403 whether held or not. Asked which blobs are missing, it
// learns the same of them: a blob outside its jobs is missing to it, held
// or not, in a reply no different from that of a blob nobody holds.
func TestRunnerReadsOnlyItsOwnBlobs(t *testing.T) {
	var mu sync.Mutex
	now := time.Now()
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), clock, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := blobs.Open(t.TempDir())
	s, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, MaxWait: 200 * time.Millisecond, Blobs: st})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); q.Close() })
	put := func(b []byte) string {
		h, err := st.PutBytes(b)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	// Each runner's turn changes one file, under a tree of one more.
	type side struct {
		tok              string
		file, tree, cs   string
		inTree, fileName string
	}
	sides := map[string]*side{"a": {}, "b": {}}
	for name, sd := range sides {
		sd.tok = enrollOther(t, srv, 1).Token
		sd.file = put([]byte("changed by " + name))
		sd.inTree = put([]byte("in the tree of " + name))
		sd.tree = put(workspace.EncodeTree([]workspace.TreeEntry{{Name: "x.txt", Hash: sd.inTree, Mode: 0o644, Size: 1}}))
		b, _ := json.Marshal(workspace.Changeset{Space: "s_" + name, Checkpoint: "t", Snapshot: sd.tree, Files: []workspace.FileChange{
			{Path: "c.txt", Now: &workspace.File{Hash: sd.file, Size: 1, Mode: 0o644}}}})
		sd.cs = put(b)
		makeJob(t, q, queue.Spec{Harness: "claude", Prompt: "p", Session: ids.SessionID("s_" + name)})
		var taken TakenWork
		if code := send(t, srv, sd.tok, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &taken); code != 200 || taken.Job == nil {
			t.Fatalf("take %s: %d", name, code)
		}
		base := "/api/v0/runner/attempts/" + taken.Attempt.ID
		if code := send(t, srv, sd.tok, "POST", base+"/start", AttemptCall{Number: 1}, nil); code != 200 {
			t.Fatalf("start %s: %d", name, code)
		}
		res, _ := json.Marshal(queue.Result{Changeset: sd.cs})
		if code := send(t, srv, sd.tok, "POST", base+"/finish", FinishCall{Number: 1, Status: queue.Finished, Result: res}, nil); code != 200 {
			t.Fatalf("finish %s: %d", name, code)
		}
	}
	nobody := put([]byte("no job names this"))
	a, b := sides["a"], sides["b"]
	get := func(tok, h string) int {
		t.Helper()
		req, _ := http.NewRequest("GET", srv.URL+BlobPath+h, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	pack := func(tok string, hs ...string) int {
		t.Helper()
		return send(t, srv, tok, "POST", "/api/v0/runner/packs/fetch", blobs.FetchRequest{Hashes: hs}, nil)
	}
	for _, h := range []string{a.file, a.cs, a.tree, a.inTree} {
		if code := get(a.tok, h); code != 200 {
			t.Errorf("its own blob %s: %d", h, code)
		}
	}
	if code := pack(a.tok, a.file, a.cs, a.tree, a.inTree); code != 200 {
		t.Errorf("its own pack: %d", code)
	}
	ctx := context.Background()
	if err := (blobs.Local{Store: mustStore(t), From: blobs.Client{URL: srv.URL, Token: a.tok}}).Fetch(ctx, []string{a.file}); err != nil {
		t.Errorf("its own fetch: %v", err)
	}
	for _, h := range []string{b.file, b.cs, b.tree, b.inTree, nobody, "ab" + nobody[2:]} {
		if code := get(a.tok, h); code != 403 {
			t.Errorf("another's blob %s: %d, want 403", h, code)
		}
	}
	if code := pack(a.tok, a.file, b.file); code != 403 {
		t.Errorf("a pack with another's blob: %d, want 403", code)
	}
	if code := pack(b.tok, b.file, b.inTree); code != 200 {
		t.Errorf("b's own pack: %d", code)
	}
	// The raw reply to a missing ask, with each hash of it put back as its
	// place in the ask, so two replies compare whole.
	missing := func(tok string, hs ...string) (int, string, []string) {
		t.Helper()
		body, _ := json.Marshal(blobs.MissingRequest{Hashes: hs})
		req, _ := http.NewRequest("POST", srv.URL+"/api/v0/runner/blobs", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var r blobs.MissingReply
		_ = json.Unmarshal(raw, &r)
		shape := string(raw)
		for i, h := range hs {
			shape = strings.ReplaceAll(shape, h, "#"+strconv.Itoa(i))
		}
		return resp.StatusCode, resp.Header.Get("Content-Type") + " " + shape, r.Missing
	}
	unheld := hex.EncodeToString(func() []byte { s := sha256.Sum256([]byte("nobody holds this")); return s[:] }())
	if _, err := st.Open(ctx, unheld); err == nil {
		t.Fatal("the unheld blob is held")
	}
	// Another's blob, held, answers exactly as a blob nobody holds.
	for _, h := range []string{a.file, a.cs, a.tree, a.inTree, nobody} {
		code, shape, got := missing(b.tok, h)
		wantCode, wantShape, _ := missing(b.tok, unheld)
		if code != 200 || !slices.Equal(got, []string{h}) {
			t.Errorf("b asks about another's blob %s: %d %v, want it missing", h, code, got)
		}
		if code != wantCode || shape != wantShape {
			t.Errorf("b asks about another's blob %s: %d %q, and about an unheld one: %d %q", h, code, shape, wantCode, wantShape)
		}
	}
	// Mixed with its own, in the order asked, a repeat kept.
	if code, _, got := missing(b.tok, a.file, b.file, unheld, b.inTree, a.file); code != 200 || !slices.Equal(got, []string{a.file, unheld, a.file}) {
		t.Errorf("b asks about a mix: %d %v", code, got)
	}
	// Its own blobs are held to it.
	if code, _, got := missing(a.tok, a.file, a.cs, a.tree, a.inTree, unheld, b.file); code != 200 || !slices.Equal(got, []string{unheld, b.file}) {
		t.Errorf("a asks about its own: %d %v, want only the unheld and b's", code, got)
	}
	// Long after the attempts ended, neither reads its old job's blobs.
	mu.Lock()
	now = now.Add(RecentRead + time.Minute)
	mu.Unlock()
	if code := get(a.tok, a.file); code != 403 {
		t.Errorf("an old job's blob: %d, want 403", code)
	}
	if code := pack(b.tok, b.file); code != 403 {
		t.Errorf("an old job's pack: %d, want 403", code)
	}
	if code, _, got := missing(a.tok, a.file, unheld); code != 200 || !slices.Equal(got, []string{a.file, unheld}) {
		t.Errorf("a asks about an old job's blob: %d %v, want it missing", code, got)
	}
}

// When the walk of a runner's own jobs fails, on a changeset or a tree in
// them that cannot be read, a missing ask fails the same way whatever it asks
// about: a held blob and an unheld one get the same answer, so the error
// tells nothing of what the store holds (review: the held were checked
// against the jobs and got 500, the unheld skipped it and got 200).
func TestMissingFailsAlikeWhenTheScopeCannotBeRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		bad  func(put func([]byte) string) string // the changeset the job names
	}{
		{"a changeset that is not one", func(put func([]byte) string) string { return put([]byte("not a changeset")) }},
		{"a tree that is not one", func(put func([]byte) string) string {
			b, _ := json.Marshal(workspace.Changeset{Space: "s_c", Checkpoint: "t", Snapshot: put([]byte("not a tree"))})
			return put(b)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), time.Now, "own_0123456789abcdef")
			if err != nil {
				t.Fatal(err)
			}
			st := mustStore(t)
			s, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, MaxWait: 200 * time.Millisecond, Blobs: st})
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(s)
			t.Cleanup(func() { srv.Close(); q.Close() })
			put := func(b []byte) string {
				h, err := st.PutBytes(b)
				if err != nil {
					t.Fatal(err)
				}
				return h
			}
			tok := enrollOther(t, srv, 1).Token
			makeJob(t, q, queue.Spec{Harness: "claude", Prompt: "p", Session: "s_c", ApplyFrom: tc.bad(put)})
			var taken TakenWork
			if code := send(t, srv, tok, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &taken); code != 200 || taken.Job == nil {
				t.Fatalf("take: %d", code)
			}
			held := put([]byte("another session's file"))
			sum := sha256.Sum256([]byte("nobody holds this"))
			unheld := hex.EncodeToString(sum[:])
			ask := func(h string) (int, string) {
				t.Helper()
				body, _ := json.Marshal(blobs.MissingRequest{Hashes: []string{h}})
				req, _ := http.NewRequest("POST", srv.URL+"/api/v0/runner/blobs", bytes.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+tok)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				raw, _ := io.ReadAll(resp.Body)
				return resp.StatusCode, resp.Header.Get("Content-Type") + " " + strings.ReplaceAll(string(raw), h, "#")
			}
			hc, hs := ask(held)
			uc, us := ask(unheld)
			if hc != uc || hs != us {
				t.Errorf("held: %d %q; unheld: %d %q", hc, hs, uc, us)
			}
			if hc != http.StatusInternalServerError {
				t.Errorf("the walk did not fail: %d %q", hc, hs)
			}
		})
	}
}

// A whole walk of the same roots is not walked again for a hash it did not
// reach: every new file of an upload is such a hash, so the upload's asks
// read the runner's trees once. Seen here by spoiling a tree after the
// first ask: a second walk would fail on it.
func TestMissingWalksAWholeScopeOnce(t *testing.T) {
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), time.Now, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	st := mustStore(t)
	s, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, MaxWait: 200 * time.Millisecond, Blobs: st})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); q.Close() })
	file, _ := st.PutBytes([]byte("in the tree"))
	tree, _ := st.PutBytes(workspace.EncodeTree([]workspace.TreeEntry{{Name: "x.txt", Hash: file, Mode: 0o644, Size: 1}}))
	b, _ := json.Marshal(workspace.Changeset{Space: "s_w", Checkpoint: "t", Snapshot: tree})
	cs, _ := st.PutBytes(b)
	tok := enrollOther(t, srv, 1).Token
	makeJob(t, q, queue.Spec{Harness: "claude", Prompt: "p", Session: "s_w", ApplyFrom: cs})
	var taken TakenWork
	if code := send(t, srv, tok, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &taken); code != 200 || taken.Job == nil {
		t.Fatalf("take: %d", code)
	}
	ask := func(hs ...string) (int, []string) {
		t.Helper()
		var r blobs.MissingReply
		code := send(t, srv, tok, "POST", "/api/v0/runner/blobs", blobs.MissingRequest{Hashes: hs}, &r)
		return code, r.Missing
	}
	sum := sha256.Sum256([]byte("a new file"))
	fresh := hex.EncodeToString(sum[:])
	if code, got := ask(file, fresh); code != 200 || !slices.Equal(got, []string{fresh}) {
		t.Fatalf("first ask: %d %v", code, got)
	}
	if err := os.WriteFile(st.Path(tree), []byte("spoiled"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, got := ask(fresh, file); code != 200 || !slices.Equal(got, []string{fresh}) {
		t.Errorf("second ask walked again: %d %v", code, got)
	}
}

func mustStore(t *testing.T) *blobs.Store {
	t.Helper()
	st, err := blobs.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

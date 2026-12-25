package settings

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A read of the database takes the settings version and the value from one
// transaction: another handle that writes between the two reads is not seen
// by either. Read one query after the other, the version would be the old
// one and the value the new one.
func TestDBReadOneTransaction(t *testing.T) {
	dir := t.TempDir()
	a := openTestDB(t, dir)
	b := openTestDB(t, dir)
	_, v0, rev0, err := a.PolicyAt()
	if err != nil {
		t.Fatal(err)
	}
	afterVersionRead = func() {
		afterVersionRead = nil // b's own write reads the state too
		if _, _, err := b.SetPolicy(Policy{Forbid: []string{"written in between"}}, Any); err != nil {
			t.Error(err)
		}
	}
	_, v, rev, err := a.PolicyAt()
	afterVersionRead = nil
	if err != nil {
		t.Fatal(err)
	}
	if rev != rev0 || v != v0 {
		t.Fatalf("read %q at settings version %d; that version held %q at %d", v, rev, v0, rev0)
	}
	// The write is there for the next read.
	if _, _, rev, _ := a.PolicyAt(); rev <= rev0 {
		t.Fatalf("the write in between is missing: version %d", rev)
	}
}

// A runner answers with the settings version the server sent, and with
// NoRevision when a server before 0.5 sent none: its 0 is not a version.
func TestRemoteRevision(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(body))
	}))
	defer srv.Close()
	r := &Remote{Server: srv.URL, Local: "/data"}
	r.Enrolled("rn_1", "rt_1")
	for _, tc := range []struct {
		body string
		want int64
	}{
		{`{"permissions":{},"permissions_version":"p","settings_version":7}`, 7},
		{`{"permissions":{},"permissions_version":"p","settings_version":0}`, 0},
		{`{"permissions":{},"permissions_version":"p"}`, NoRevision},
	} {
		body = tc.body
		if _, _, rev, err := PolicyAt(r); err != nil || rev != tc.want {
			t.Errorf("PolicyAt of %s: %d %v, want %d", tc.body, rev, err, tc.want)
		}
	}
}

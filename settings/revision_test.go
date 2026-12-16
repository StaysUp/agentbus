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
	for _, tc := range []struct {
		name string
		read func() (string, int64, error)
	}{
		{"instructions", func() (string, int64, error) {
			text, _, rev, err := a.InstructionsAt()
			return text, rev, err
		}},
		{"policy", func() (string, int64, error) {
			p, _, rev, err := a.PolicyAt()
			return string(policyVersion(p)), rev, err
		}},
	} {
		text0, _, rev0, _ := a.InstructionsAt()
		p0, _, _, _ := a.PolicyAt()
		want := text0
		if tc.name == "policy" {
			want = string(policyVersion(p0))
		}
		afterVersionRead = func() {
			afterVersionRead = nil // b's own write reads the state too
			if _, err := b.SetInstructions(tc.name+" written in between", Any); err != nil {
				t.Error(err)
			}
			cost := 9.0
			p := Policy{}
			p.Limits.MaxCostUSDPerTree = &cost
			if _, _, err := b.SetPolicy(p, Any); err != nil {
				t.Error(err)
			}
		}
		got, rev, err := tc.read()
		afterVersionRead = nil
		if err != nil {
			t.Fatal(err)
		}
		if rev != rev0 || got != want {
			t.Fatalf("%s: read %q at settings version %d; that version held %q at %d", tc.name, got, rev, want, rev0)
		}
		// The write is there for the next read.
		if _, _, rev, _ := a.InstructionsAt(); rev <= rev0 {
			t.Fatalf("%s: the write in between is missing: version %d", tc.name, rev)
		}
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
		{`{"permissions":{},"permissions_version":"p","instructions":"hi","instructions_version":"i","settings_version":7}`, 7},
		{`{"permissions":{},"permissions_version":"p","instructions":"hi","instructions_version":"i","settings_version":0}`, 0},
		{`{"permissions":{},"permissions_version":"p","instructions":"hi","instructions_version":"i"}`, NoRevision},
	} {
		body = tc.body
		if _, _, rev, err := PolicyAt(r); err != nil || rev != tc.want {
			t.Errorf("PolicyAt of %s: %d %v, want %d", tc.body, rev, err, tc.want)
		}
		if _, _, rev, err := InstructionsAt(r); err != nil || rev != tc.want {
			t.Errorf("InstructionsAt of %s: %d %v, want %d", tc.body, rev, err, tc.want)
		}
	}
}

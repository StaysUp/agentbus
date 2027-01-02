package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/runner"
)

const ctlA, ctlB = "ctl_00000000000000aa", "ctl_00000000000000bb"

// saysControl is an address where the control *id answers that it is *id and
// that it let in the runner whose token's proof it is sent, known, by the token
// itself. "" is an address whose control is away. It fails on a token, or on
// anything but the proof, which another control would read.
func saysControl(t *testing.T, id *string, known string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if *id == "" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		q := r.URL.Query()
		proof := q.Get("proof")
		if q.Del("proof"); r.Header.Get("Authorization") != "" || len(q) > 0 || proof != "" && proof == queue.HashToken(joinedToken) {
			t.Errorf("a control was told more than a proof for it: %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(jobs.ControlAnswer{Control: *id, Known: known != "" && proof == queue.RunnerProof(*id, queue.HashToken(known))})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// joinedToken is the runner token in each of joinedFolder's folders.
const joinedToken = "abr_x"

// joinedFolder makes the runner folder root one that joined. control and its addresses are its mark; "" leaves none, as a
// runner before 0.8.1 does.
func joinedFolder(t *testing.T, root, control string, addresses ...string) {
	t.Helper()
	if _, err := runnerFolders(root); err != nil {
		t.Fatal(err)
	}
	if err := runner.SaveIdentity(filepath.Join(stateOf(root), runnerState), queue.Runner{ID: "run_0123456789abcdef"}, joinedToken, 1, 1); err != nil {
		t.Fatal(err)
	}
	for _, a := range addresses {
		if err := markControl(stateOf(root), control, a); err != nil {
			t.Fatal(err)
		}
	}
}

// Each control has a folder, whatever the address it is reached by, and join and
// runner choose the same one.
func TestEachControlHasItsRunnerFolder(t *testing.T) {
	t.Parallel()
	first := filepath.Join(t.TempDir(), runnerFolderName)
	ofA, ofB := first+"-00000000000000aa", first+"-00000000000000bb"
	a, b := ctlA, ctlB
	addr1, addr2, other := saysControl(t, &a, ""), saysControl(t, &a, ""), saysControl(t, &b, "")
	choose := func(url string, joining bool) (string, error) {
		return controlFolder(context.Background(), http.DefaultClient, first, url, joining)
	}
	want := func(what, url string, joining bool, folder string) {
		t.Helper()
		if got, err := choose(url, joining); err != nil || got != folder {
			t.Errorf("%s: %q %v, want %s", what, got, err, folder)
		}
	}
	// The first folder is up's: a control joined now is not put in it.
	joinedFolder(t, first, "ctl_00000000000000cc", "http://127.0.0.1:8787")
	if _, err := choose(addr1.URL, false); !errors.Is(err, runner.ErrNotSignedIn) {
		t.Errorf("a runner of a control never joined: %v", err)
	}
	want("join", addr1.URL, true, ofA)
	if _, err := os.Stat(ofA); err == nil {
		t.Error("choosing a folder made it")
	}
	joinedFolder(t, ofA, ctlA, addr1.URL)
	want("the runner", addr1.URL, false, ofA)
	want("the same control at another address", addr2.URL, false, ofA)
	want("the same control at another address, joined again", addr2.URL+"/", true, ofA)
	want("a second control", other.URL, true, ofB)
	joinedFolder(t, ofB, ctlB, other.URL)
	want("the second control's runner", other.URL, false, ofB)

	// Another control at the address of the first.
	a = ctlB
	want("another control at that address", addr1.URL, false, ofB)
	// While no control answers there, the one last reached there.
	a = ""
	want("the address while control is away", addr1.URL, false, ofA)
	if err := markControl(stateOf(ofB), ctlB, strings.ToUpper(addr1.URL[:4])+addr1.URL[4:]+"/"); err != nil {
		t.Fatal(err)
	}
	want("the address while away, after the second control was there", addr1.URL, false, ofB)
	if _, err := choose(addr2.URL, false); err == nil || !strings.Contains(err.Error(), "did not say which control it is") {
		t.Errorf("an address never used, with control away: %v", err)
	}
	if _, err := choose(addr1.URL, true); !errors.Is(err, errControlAway) {
		t.Errorf("a join with control away: %v", err)
	}
}

// A machine that joined before 0.8.1 keeps its folder, which does not say whose
// it is: control knows its runner by a proof of the token. Another control does not,
// and gets a folder of its own.
func TestAMachineThatJoinedBeforeKeepsItsFolder(t *testing.T) {
	t.Parallel()
	first := filepath.Join(t.TempDir(), runnerFolderName)
	joinedFolder(t, first, "")
	a, b := ctlA, ctlB
	its, other := saysControl(t, &a, joinedToken), saysControl(t, &b, "abr_another")
	for _, joining := range []bool{true, false} {
		if got, err := controlFolder(context.Background(), http.DefaultClient, first, its.URL, joining); err != nil || got != first {
			t.Errorf("its control, joining %t: %q %v", joining, got, err)
		}
	}
	if got, err := controlFolder(context.Background(), http.DefaultClient, first, other.URL, true); err != nil || got != first+"-00000000000000bb" {
		t.Errorf("another control: %q %v", got, err)
	}
	if _, err := controlFolder(context.Background(), http.DefaultClient, first, other.URL, false); !errors.Is(err, runner.ErrNotSignedIn) {
		t.Errorf("another control's runner: %v: its token would go to a control it never joined", err)
	}
	// Started while its control is away, as at a boot, it waits in its folder.
	a = ""
	if got, err := controlFolder(context.Background(), http.DefaultClient, first, its.URL, false); err != nil || got != first {
		t.Errorf("its control away: %q %v", got, err)
	}
}

// What answers as a control of another release, or with an id that is no id,
// names no folder.
func TestNoFolderFromAStrangeAnswer(t *testing.T) {
	t.Parallel()
	for _, body := range []string{`{"control":"ctl_../../../etc"}`, `{}`, ``} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
		got, err := controlFolder(context.Background(), srv.Client(), filepath.Join(t.TempDir(), "r"), srv.URL, true)
		srv.Close()
		if got != "" || err == nil {
			t.Errorf("%q: %q %v", body, got, err)
		}
	}
}

// The mark holds no name or password of the address.
func TestTheMarkHoldsNoPassword(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	if err := markControl(state, ctlA, "https://me:hunter2@control.example/"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(state, controlFile))
	if strings.Contains(string(b), "hunter2") || !strings.Contains(string(b), `"https://control.example"`) {
		t.Errorf("%s", b)
	}
}

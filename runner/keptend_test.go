package runner

import (
	"os"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// A turn that ran in a copy as the runner was updated: its kept end is sent as
// failed, its changes not kept, and its copy is not read.
func TestAKeptEndOfACopyIsNotRead(t *testing.T) {
	f := queue.Finish{Status: queue.Finished, Result: mustJSON(queue.Result{State: "finished"})}
	keptOfCopy(&f, queue.KindTurn, "ws_0123456789abcdef")
	if res, _ := queue.ReadResult(f.Result); f.Status != queue.Failed || f.Reason != ReasonChangesNotKept || res.Error != copyNotRead {
		t.Errorf("it ends %+v %+v", f, res)
	}
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

package runner

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/workspace"
)

// gitOnAFullDisk puts a git first on PATH that, while the file it answers is
// there, fails to write an index as git does on a full disk.
func gitOnAFullDisk(t *testing.T) (full string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git here")
	}
	dir := t.TempDir()
	full = filepath.Join(dir, "full")
	script := "#!/bin/sh\nif [ -e '" + full + "' ]; then\n\tfor a; do\n\t\tif [ \"$a\" = update-index ]; then\n" +
		"\t\t\techo \"fatal: unable to write new index file: No space left on device\" >&2\n\t\t\texit 128\n\t\tfi\n\tdone\nfi\n" +
		"exec '" + git + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return full
}

// A turn whose changes could not be recorded because the disk was full says
// so: it blamed a file that could not be read and asked the person to make
// it readable, which helps nothing. A runner that starts again and sends the
// kept end says the same.
func TestEndOnAFullDiskSaysSo(t *testing.T) {
	full := gitOnAFullDisk(t)
	w := newUpdateWorld(t)
	control := &finishes{}
	r := w.runner(t, control, w.store)
	at := w.attempt(r)
	write(t, filepath.Join(w.space.Dir, "a.txt"), "the turn's\n")
	write(t, full, "")
	at.localChanges()

	// As keep writes it and the next runner reads it (pending.go).
	b, err := json.Marshal(kept{Changes: at.endChanges, ChangesOK: at.endOK})
	if err != nil {
		t.Fatal(err)
	}
	var k kept
	if err := json.Unmarshal(b, &k); err != nil {
		t.Fatal(err)
	}
	again := w.attempt(r)
	again.endChanges, again.endOK = k.Changes, k.ChangesOK

	for name, at := range map[string]*attempt{"the runner": at, "a runner started again": again} {
		f := queue.Finish{Status: queue.Finished, Result: mustJSON(queue.Result{State: "finished"})}
		at.addChanges(context.Background(), &f)
		res, err := queue.ReadResult(f.Result)
		if err != nil {
			t.Fatal(err)
		}
		if f.Status != queue.Failed || f.Reason != ReasonChangesNotKept || res.Error != endDiskFull {
			t.Errorf("%s: %s, %s, %q, want failed, %s, %q", name, f.Status, f.Reason, res.Error, ReasonChangesNotKept, endDiskFull)
		}
	}
}

// A turn that had already failed keeps its own error, and its changes say
// the disk was full and what to do: a full disk often fails the agent too.
func TestFailedTurnOnAFullDiskSaysWhatToDo(t *testing.T) {
	full := gitOnAFullDisk(t)
	w := newUpdateWorld(t)
	at := w.attempt(w.runner(t, &finishes{}, w.store))
	write(t, filepath.Join(w.space.Dir, "a.txt"), "the turn's\n")
	write(t, full, "")
	f := queue.Finish{Status: queue.Failed, Result: mustJSON(queue.Result{State: "failed", Error: "the agent's own"})}
	at.addChanges(context.Background(), &f)
	res, err := queue.ReadResult(f.Result)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != queue.Failed || res.Error != "the agent's own" {
		t.Errorf("%s, %q, want failed with the agent's own error", f.Status, res.Error)
	}
	if res.Changes == nil || !strings.Contains(res.Changes.Error, "do not close it") || !strings.Contains(res.Changes.Error, "free some space") {
		t.Errorf("changes %+v, want them to say to keep the copy and free some space", res.Changes)
	}
}

// A checkpoint that failed for another reason still says a file could not
// be read.
func TestEndNotReadStillSaysSo(t *testing.T) {
	w := newUpdateWorld(t)
	at := w.attempt(w.runner(t, &finishes{}, w.store))
	at.endChanges, at.endOK = &workspace.Changes{Kind: workspace.KindSnapshot, Files: []workspace.Change{}, Error: changesNotRead}, false
	f := queue.Finish{Status: queue.Finished, Result: mustJSON(queue.Result{State: "finished"})}
	at.addChanges(context.Background(), &f)
	if res, _ := queue.ReadResult(f.Result); res.Error != endNotRead {
		t.Errorf("error %q, want %q", res.Error, endNotRead)
	}
}

// A copy that cannot be made because the disk is full says so.
func TestCopyOnAFullDiskSaysSo(t *testing.T) {
	full := gitOnAFullDisk(t)
	folder := t.TempDir()
	write(t, filepath.Join(folder, "a.txt"), "one\n")
	write(t, full, "")
	control := &settings.RunnerSettings{Permissions: settings.DefaultPolicy(), PermissionsVersion: "v1",
		Instructions: settings.DefaultInstructions}
	r := &Runner{cfg: Config{Workdir: filepath.Join(t.TempDir(), "copies"), Logf: t.Logf}}
	at := &attempt{r: r, settings: control, job: queue.Job{ID: "j1", Kind: queue.KindTurn,
		Spec: queue.Spec{Harness: "claude", Folder: folder, Isolate: true, Prompt: "hi", Workspace: "ws_0123456789abcdef"}}}
	if res := r.prepare(context.Background(), at); res == nil || res.Refused != copyDiskFull {
		t.Fatalf("prepare: %+v, want the turn refused with %q", res, copyDiskFull)
	}
}

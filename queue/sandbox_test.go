package queue

import "testing"

// A turn of a Sandbox workspace runs in the Sandbox wall, and no other job
// does: the level is the workspace's, by its mode, and only for a turn in a
// copy. Every other turn runs in the Copy wall, one whose job says nothing of
// the box too, but one in the folder as it is that asks for none. RulesApply is true for it alone.
func TestWallOf(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind string
		spec Spec
		want string
	}{
		{"in the folder", KindTurn, Spec{Folder: "/x"}, WallCopy},
		{"in the folder, no box", KindTurn, Spec{Folder: "/x", AgentBox: "none"}, ""},
		{"another word is the box", KindTurn, Spec{Folder: "/x", AgentBox: "None"}, WallCopy},
		{"a copy keeps its box", KindTurn, Spec{Folder: "/x", Isolate: true, AgentBox: "none"}, WallCopy},
		{"a sandbox keeps its box", KindTurn, Spec{Folder: "/x", Isolate: true, Mode: ModeSandbox, AgentBox: "none"}, WallSandbox},
		{"copy", KindTurn, Spec{Folder: "/x", Isolate: true}, WallCopy},
		{"sandbox", KindTurn, Spec{Folder: "/x", Isolate: true, Mode: ModeSandbox}, WallSandbox},
		{"sandbox worktree", KindTurn, Spec{RepoRef: "fld_0123456789abcdef", Mode: ModeSandbox}, WallSandbox},
		{"a sandbox mode with no copy is copy", KindTurn, Spec{Folder: "/x", Mode: ModeSandbox}, WallCopy},
		{"an unknown mode is copy", KindTurn, Spec{Folder: "/x", Isolate: true, Mode: "other"}, WallCopy},
		{"not a turn", KindPutAway, Spec{Isolate: true, Mode: ModeSandbox}, ""},
	} {
		if got := WallOf(tc.kind, tc.spec); got != tc.want {
			t.Errorf("%s: wall %q, want %q", tc.name, got, tc.want)
		}
		if got := RulesApply(tc.kind, tc.spec); got != (tc.want == WallSandbox) {
			t.Errorf("%s: RulesApply %v with wall %q", tc.name, got, tc.want)
		}
	}
}

// A Sandbox turn goes only to a runner that lists the sandbox level. A
// runner of a build that knows Copy alone never runs it as a Copy turn: with
// no runner listing the level it takes the job to refuse it, and the job it
// is handed names the sandbox wall.
func TestTakeRoutesSandbox(t *testing.T) {
	q, c := open(t)
	old := capsRunner(t, q, nil, &Capabilities{OS: "darwin"})
	copyOnly := capsRunner(t, q, nil, walls(WallCopy))
	both := capsRunner(t, q, nil, walls(WallCopy, WallSandbox))

	j := makeJob(t, q, Spec{Harness: "claude", Folder: "/x", Isolate: true, Mode: ModeSandbox})
	if j.Spec.Wall != WallSandbox {
		t.Fatalf("a Sandbox workspace's turn has wall %q, want sandbox", j.Spec.Wall)
	}
	if got := takes(t, q, old); got != "" {
		t.Fatalf("a runner that reported no wall took Sandbox job %s", got)
	}
	if got := takes(t, q, copyOnly); got != "" {
		t.Fatalf("a runner with the copy wall alone took Sandbox job %s while another lists sandbox", got)
	}
	if got := takes(t, q, both); got != j.ID {
		t.Fatalf("the runner with the sandbox wall took %q, want %s", got, j.ID)
	}

	// A Copy job still goes to the runner that lists copy alone.
	cj := makeJob(t, q, Spec{Harness: "claude", Folder: "/y", Isolate: true})
	if got := takes(t, q, copyOnly); got != cj.ID {
		t.Fatalf("the copy-only runner took %q, want Copy job %s", got, cj.ID)
	}

	// No fresh runner lists sandbox: the copy-only runner takes the job, to
	// refuse it, and is handed its wall.
	if _, err := q.db.Exec(`UPDATE runners SET seen = ? WHERE id = ?`, nanos(c.now().Add(-2*RunnerFresh)), both.ID); err != nil {
		t.Fatal(err)
	}
	j2 := makeJob(t, q, Spec{Harness: "claude", Folder: "/z", Isolate: true, Mode: ModeSandbox})
	if got := takes(t, q, old); got != "" {
		t.Fatalf("a runner that reported no wall took %s", got)
	}
	got, _, ok, _, err := q.Take(copyOnly.ID, lease, laneOf(false))
	if err != nil || !ok || got.ID != j2.ID {
		t.Fatalf("with no fresh runner listing sandbox, %q %v %v was taken, want %s", got.ID, ok, err, j2.ID)
	}
	if got.Spec.Wall != WallSandbox {
		t.Fatalf("the Sandbox job was handed with wall %q, want sandbox", got.Spec.Wall)
	}
}

// A Sandbox job whose stamp is gone is still a Sandbox job: the rule reads
// the workspace's mode on the job, in SQL as in Go.
func TestUnstampedSandboxJobKeepsItsWall(t *testing.T) {
	q, _ := open(t)
	copyOnly := capsRunner(t, q, nil, walls(WallCopy))
	both := capsRunner(t, q, nil, walls(WallCopy, WallSandbox))
	j := makeJob(t, q, Spec{Harness: "agy", Folder: "/x", Isolate: true, Mode: ModeSandbox})
	if _, err := q.db.Exec(`UPDATE jobs SET spec = json_remove(spec, '$.wall') WHERE id = ?`, j.ID); err != nil {
		t.Fatal(err)
	}
	if got := takes(t, q, copyOnly); got != "" {
		t.Fatalf("the copy-only runner took the unstamped Sandbox job %s", got)
	}
	got, _, ok, _, err := q.Take(both.ID, lease, laneOf(false))
	if err != nil || !ok || got.ID != j.ID || got.Spec.Wall != WallSandbox {
		t.Fatalf("the sandbox runner took %q %v %v with wall %q, want %s with sandbox", got.ID, ok, err, got.Spec.Wall, j.ID)
	}
}

package queue

import (
	"errors"
	"strings"
	"testing"

	"github.com/staysup/agentbus/ids"
)

// Every turn job gets its message's id from control when it is made, never
// from the caller: a key retry answers the same id, and a caller that sends
// one has it replaced.
func TestEveryTurnHasItsOwnMessageID(t *testing.T) {
	q, _ := open(t)
	a, err := askTurn(q, asked("p", "t_1", "p", 1), "k1")
	if err != nil {
		t.Fatal(err)
	}
	b, err := askTurn(q, asked("p", "t_1", "p", 1), "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(a.Links.Message), "m_") || len(a.Links.Message) != 18 || a.Links.Message == b.Links.Message {
		t.Fatalf("messages %q and %q, want two distinct m_ ids", a.Links.Message, b.Links.Message)
	}
	again, err := askTurn(q, asked("p", "t_1", "p", 1), "k1")
	if err != nil || again.ID != a.ID || again.Links.Message != a.Links.Message {
		t.Fatalf("a key retry: %s %q %v, want %s %q", again.ID, again.Links.Message, err, a.ID, a.Links.Message)
	}
	// The id is not part of what was asked: a caller's own id is ignored by
	// the key check, and a new job's id is control's.
	l := asked("p", "t_1", "p", 1)
	l.Message = "m_callermade"
	if again, err := askTurn(q, l, "k1"); err != nil || again.ID != a.ID || again.Links.Message != a.Links.Message {
		t.Fatalf("a key retry naming its own message: %s %q %v", again.ID, again.Links.Message, err)
	}
	if c, err := askTurn(q, l, ""); err != nil || c.Links.Message == "m_callermade" || c.Links.Message == "" {
		t.Fatalf("a new job naming its own message: %q %v", c.Links.Message, err)
	}
}

// What a turn answers is fixed when its job is made: a caller's message
// answers itself, a delivered result the session's target then, and a turn
// made later never changes an earlier one's (CodeRabbit, two rounds on the
// earlier scan of the session's rows).
func TestAnsweringIsFixedWhenMade(t *testing.T) {
	q, _ := open(t)
	ask, err := askTurn(q, asked("p", "t_1", "p", 1), "")
	if err != nil {
		t.Fatal(err)
	}
	s := ask.Session
	in := func(l Links) Job {
		t.Helper()
		j, _, err := q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "claude", Session: ids.SessionID(s), Folder: "/x", Isolate: true, Prompt: "hi"}, l, testLimits, nil)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	result := func() Links {
		return Links{ResultOf: &ResultOf{Job: "job_r", Kind: KindTurn, Session: "s_review", Turn: "t_review"}}
	}
	// The thread hears its reviewer: a result delivered into it.
	heard := in(result())
	if heard.Links.Message == "" || heard.Links.Message == ask.Links.Message {
		t.Fatalf("the result's own message %q", heard.Links.Message)
	}
	if ask.Answering() != ask.Links.Message || heard.Answering() != ask.Links.Message {
		t.Fatalf("the ask answers %q, the result %q; want both the ask %q", ask.Answering(), heard.Answering(), ask.Links.Message)
	}
	// A follow-up ask, then a result after it: the result answers the
	// follow-up, and the earlier turns still answer the first ask.
	next := in(asked("p", "t_2", "p", 1))
	after := in(result())
	if next.Answering() != next.Links.Message || after.Answering() != next.Links.Message {
		t.Fatalf("the follow-up answers %q, the result after it %q; want %q", next.Answering(), after.Answering(), next.Links.Message)
	}
	for _, j := range []Job{ask, heard} {
		again, err := q.Get(DefaultTeam, j.ID)
		if err != nil || again.Answering() != ask.Links.Message {
			t.Fatalf("%s answers %q after the follow-up (%v), want %q", j.ID, again.Answering(), err, ask.Links.Message)
		}
	}
	// A result in a session with no turn answers nothing; so does a command.
	if (Job{Kind: KindExec}).Answering() != "" {
		t.Fatal("a command answers a message")
	}
	// A caller's answers is control's, never sent.
	l := asked("p", "t_3", "p", 1)
	l.Answers = "m_callermade"
	if c, err := askTurn(q, l, ""); err != nil || c.Answering() != c.Links.Message {
		t.Fatalf("a caller-sent answers: %q %v", c.Answering(), err)
	}
}

// A delivered result names the ask it answers, and has a message of its own.
func TestDeliveryRepliesToTheAsk(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 5)
	parent := job(t, q, "")
	_, pa := take(t, q, r)
	if _, _, err := q.Start(r.ID, pa.ID, pa.Number, lease); err != nil {
		t.Fatal(err)
	}
	links := asked(parent.Session, parent.Turn, parent.Session, 1)
	child, err := askTurn(q, links, "")
	if err != nil {
		t.Fatal(err)
	}
	did, why, err := q.deliverResult(DefaultTeam, "on_1", parent.Session, Maker{Session: parent.Session, Turn: parent.Turn}, child, nil, nil, nil, nil, nil)
	if err != nil || why != "" || did == "" {
		t.Fatalf("deliver: %q %q %v", did, why, err)
	}
	d, err := q.Get(DefaultTeam, did)
	if err != nil {
		t.Fatal(err)
	}
	if d.Links.ResultOf == nil || d.Links.ResultOf.ReplyTo != child.Links.Message || child.Links.Message == "" {
		t.Fatalf("the delivery replies to %+v, want the ask %q", d.Links.ResultOf, child.Links.Message)
	}
	if d.Links.Message == "" || d.Links.Message == child.Links.Message || d.Links.Message == parent.Links.Message {
		t.Fatalf("the delivery's own message %q", d.Links.Message)
	}
}

// Issue #306: event.go's reply_to doc says it is "absent for a command's
// result", true while run_command made a KindExec job with no message of its
// own. run_command now asks for a turn of the shell harness instead, and that
// turn gets an Answers like any KindTurn, so its delivered result named the
// shell turn's own message as what it replies to: an id its caller was never
// given.
func TestShellTurnDeliveryHasNoReplyTo(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 5)
	parent := job(t, q, "")
	_, pa := take(t, q, r)
	if _, _, err := q.Start(r.ID, pa.ID, pa.Number, lease); err != nil {
		t.Fatal(err)
	}
	links := asked(parent.Session, parent.Turn, parent.Session, 1)
	child, _, err := q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "shell", Folder: "/x", Prompt: "echo hi"}, links, testLimits, nil)
	if err != nil {
		t.Fatal(err)
	}
	did, why, err := q.deliverResult(DefaultTeam, "on_1", parent.Session, Maker{Session: parent.Session, Turn: parent.Turn}, child, nil, nil, nil, nil, nil)
	if err != nil || why != "" || did == "" {
		t.Fatalf("deliver: %q %q %v", did, why, err)
	}
	d, err := q.Get(DefaultTeam, did)
	if err != nil {
		t.Fatal(err)
	}
	if d.Links.ResultOf == nil || d.Links.ResultOf.ReplyTo != "" {
		t.Fatalf("a command's delivery replies to %q, want none", d.Links.ResultOf.ReplyTo)
	}
}

// An older build's row (real, non-empty ReplyTo) must still be found by a
// newer build's retry (ReplyTo stripped), not refused as ErrKeyConflict.
func TestKeyRetryAcceptsALegacyReplyTo(t *testing.T) {
	q, _ := open(t)
	spec := Spec{Harness: "shell", Folder: "/x", Prompt: "echo hi"}
	first, created, err := q.Create(DefaultTeam, KindTurn, "k1", spec, Links{
		ResultOf: &ResultOf{Job: "j_1", Kind: "turn", ReplyTo: "m_old"},
	})
	if err != nil || !created {
		t.Fatalf("create: %v created=%v", err, created)
	}
	again, created, err := q.Create(DefaultTeam, KindTurn, "k1", spec, Links{
		ResultOf: &ResultOf{Job: "j_1", Kind: "turn", ReplyTo: ""},
	})
	if err != nil {
		t.Fatalf("retry with a newer build's ReplyTo: %v, want the older row back", err)
	}
	if created || again.ID != first.ID {
		t.Fatalf("retry with a newer build's ReplyTo made %q created=%v, want %q created=false", again.ID, created, first.ID)
	}
	stored, err := q.Get(DefaultTeam, first.ID)
	if err != nil || stored.Links.ResultOf == nil || stored.Links.ResultOf.ReplyTo != "m_old" {
		t.Fatalf("the stored row's own ReplyTo changed: %+v, %v", stored.Links.ResultOf, err)
	}
}

// The reverse: a new-format row (ReplyTo empty) retried with an old-format
// request (ReplyTo set) must still find it, and the row's own ReplyTo stays
// as the first request left it.
func TestKeyRetryAcceptsOldReplyToAgainstNewRow(t *testing.T) {
	q, _ := open(t)
	spec := Spec{Harness: "shell", Folder: "/x", Prompt: "echo hi"}
	first, created, err := q.Create(DefaultTeam, KindTurn, "k1", spec, Links{
		ResultOf: &ResultOf{Job: "j_1", Kind: "turn", ReplyTo: ""},
	})
	if err != nil || !created {
		t.Fatalf("create: %v created=%v", err, created)
	}
	again, created, err := q.Create(DefaultTeam, KindTurn, "k1", spec, Links{
		ResultOf: &ResultOf{Job: "j_1", Kind: "turn", ReplyTo: "m_old"},
	})
	if err != nil {
		t.Fatalf("retry with an older build's ReplyTo: %v, want the newer row back", err)
	}
	if created || again.ID != first.ID {
		t.Fatalf("retry with an older build's ReplyTo made %q created=%v, want %q created=false", again.ID, created, first.ID)
	}
	stored, err := q.Get(DefaultTeam, first.ID)
	if err != nil || stored.Links.ResultOf == nil || stored.Links.ResultOf.ReplyTo != "" {
		t.Fatalf("the stored row's own ReplyTo changed: %+v, %v", stored.Links.ResultOf, err)
	}
}

// ReplyTo is the only field a build may have moved on its own; any other
// difference still conflicts.
func TestKeyRetryStillConflictsOnARealDifference(t *testing.T) {
	q, _ := open(t)
	spec := Spec{Harness: "shell", Folder: "/x", Prompt: "echo hi"}
	if _, _, err := q.Create(DefaultTeam, KindTurn, "k1", spec, Links{
		ResultOf: &ResultOf{Job: "j_1", Kind: "turn", ReplyTo: "m_old"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.Create(DefaultTeam, KindTurn, "k1", spec, Links{
		ResultOf: &ResultOf{Job: "j_2", Kind: "turn", ReplyTo: ""},
	}); !errors.Is(err, ErrKeyConflict) {
		t.Fatalf("retry naming a different job: %v, want ErrKeyConflict", err)
	}
	if _, _, err := q.Create(DefaultTeam, KindTurn, "k2", Spec{Harness: "codex", Folder: "/x", Prompt: "echo hi"}, Links{
		ResultOf: &ResultOf{Job: "j_3", Kind: "turn", ReplyTo: "m_old"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.Create(DefaultTeam, KindTurn, "k2", Spec{Harness: "codex", Folder: "/y", Prompt: "echo hi"}, Links{
		ResultOf: &ResultOf{Job: "j_3", Kind: "turn", ReplyTo: ""},
	}); !errors.Is(err, ErrKeyConflict) {
		t.Fatalf("retry naming a different folder: %v, want ErrKeyConflict", err)
	}
}

func TestKeyRetryStaysIdempotentUnderOneBuild(t *testing.T) {
	q, _ := open(t)
	spec := Spec{Harness: "codex", Folder: "/x", Prompt: "hi"}
	for _, replyTo := range []ids.MessageID{"", "m_same"} {
		first, created, err := q.Create(DefaultTeam, KindTurn, "k_"+string(replyTo), spec, Links{
			ResultOf: &ResultOf{Job: "j_1", Kind: "turn", ReplyTo: replyTo},
		})
		if err != nil || !created {
			t.Fatalf("create (ReplyTo=%q): %v created=%v", replyTo, err, created)
		}
		again, created, err := q.Create(DefaultTeam, KindTurn, "k_"+string(replyTo), spec, Links{
			ResultOf: &ResultOf{Job: "j_1", Kind: "turn", ReplyTo: replyTo},
		})
		if err != nil || created || again.ID != first.ID {
			t.Fatalf("retry (ReplyTo=%q): %q created=%v %v, want %q created=false", replyTo, again.ID, created, err, first.ID)
		}
	}
}

package replay

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/staysup/agentbus/store"
)

// What instructs the agent belongs to its turn, in every format (standing.go).
// The layouts are those of Claude Code 2.1.358, codex-cli 0.164.0 and OpenCode
// 2.1.1, read off a local listener on 2027-01-02: codex's developer message
// holds the rule, the skills and the permissions as parts of one item, and its
// user message AGENTS.md and the environment; OpenCode's one system message
// holds its AGENTS.md and the date.

// says is what one turn's process is given, each "" for none: the rules and the
// role by the flag, the tool's own instruction file, its memory index, a
// skill, and the date and the sandbox, which are facts.
type says struct {
	rule, role, file, memory, skill, date, perm string
	// image says the prompt names one ("@pic.png"): Claude Code puts its read,
	// the image itself, in front of what instructs (2.1.358, 2027-01-02).
	image bool
	// how says the turn made no model call: "stopped" before its first, or
	// "ran" a command such as /cost or /clear, which needs no model; or that
	// the tool "compacted" its conversation after them.
	how string
}

// instructedLayout is a harness's requests with what it is given.
type instructedLayout struct {
	session
	req func(n int, p string, s says, loop bool) string
	// holds names what of says instructs in this tool's conversation: Claude
	// Code's rules and role are in its system prompt, each request's own, and
	// the skills it lists there are only ever added to.
	holds string
	// share is the history budget each turn records, 0 for the default.
	share float64
}

func textPart(kind, text string) string {
	return `{"type":"` + kind + `","text":` + jsonQuote(text) + `}`
}

var instructedLayouts = []instructedLayout{
	{session: claudeSession, req: func(n int, p string, s says, loop bool) string {
		var blocks []string
		if s.image {
			blocks = append(blocks, `{"type":"text","text":`+jsonQuote("<system-reminder>\nCalled the Read tool with the following input: {\"file_path\":\"/w/pic.png\"}\n</system-reminder>")+`,"cache_control":`+bp1h+`}`,
				`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}`)
		}
		if s.file+s.memory != "" {
			t := "<system-reminder>\nCodebase and user instructions are shown below.\n"
			for _, f := range []string{s.file, s.memory} {
				if f != "" {
					t += "\nContents of /h/" + f[:4] + ".md:\n\n" + f + "\n"
				}
			}
			blocks = append(blocks, textPart("text", t+"</system-reminder>"))
		}
		blocks = append(blocks, textPart("text", "<system-reminder>\nAttribution for git commits: none\n</system-reminder>\n"), textPart("text", p))
		env := "# Environment\nenv\n\nThe following skills are available for use with the Skill tool:\n\n- init: Initialize\n"
		if s.skill != "" {
			env += "- draw: " + s.skill + "\n"
		}
		env += "- review: Review\n\nToday's date is " + s.date + "."
		msgs := []string{`{"role":"user","content":[` + strings.Join(blocks, ",") + `]}`}
		if loop {
			msgs = append(msgs, `{"role":"system","content":`+jsonQuote(env)+`}`,
				fmt.Sprintf(`{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"U0lH"},{"type":"tool_use","id":"toolu_%d","name":"Bash","input":{"command":"ls"}}]}`, n),
				fmt.Sprintf(`{"role":"user","content":[{"tool_use_id":"toolu_%d","type":"tool_result","content":"a.txt"}]}`, n))
		} else {
			msgs = append(msgs, `{"role":"system","content":[{"type":"text","text":`+jsonQuote(env)+`,"cache_control":`+bp1h+`}]}`)
		}
		return `{"model":"claude-x","messages":[` + strings.Join(msgs, ",") + `],"system":[{"type":"text","text":"h"},{"type":"text","text":"You are Claude Code."},{"type":"text","text":` +
			jsonQuote(s.rule+s.role+" ") + `,"cache_control":` + bp1h + `}],"tools":[{"name":"Bash","input_schema":{}}],"stream":true}`
	}, holds: "Rule Role File Memo"},
	{session: codexSession, req: func(n int, p string, s says, loop bool) string {
		id := fmt.Sprintf("p%d", n)
		item := func(k, role string, kinds, texts []string) string {
			var ks, parts []string
			for i, t := range texts {
				if t != "" {
					ks, parts = append(ks, kinds[i]), append(parts, textPart("input_text", t))
				}
			}
			return `{"type":"message","id":"` + id + k + `","role":"` + role + `","content":[` + strings.Join(parts, ",") + `],` + pass(id, ks...) + `}`
		}
		skills, agents := "<skills_instructions>\n- init: Initialize\n", ""
		if s.skill != "" {
			skills += "- draw: " + s.skill + "\n"
		}
		if s.file != "" {
			agents = "# AGENTS.md instructions\n" + s.file
		}
		items := []string{`{"type":"additional_tools","id":"` + id + `-t","role":"developer","tools":[{"type":"custom","name":"exec"}]}`,
			item("-1", "developer", []string{"model.base_instructions"}, []string{"You are codex."}),
			item("-2", "developer", []string{"generic.developer_instructions", "host_skills.instructions", "permissions.instructions"}, []string{s.rule + s.role, skills, "Sandbox: " + s.perm}),
			item("-3", "user", []string{"agents_md.instructions", "environments.environment_context"}, []string{agents, "<environment_context>" + s.date + "</environment_context>"}),
			prompt(id, p)}
		if loop {
			items = append(items, strings.ReplaceAll(toolCall2, "_2", "_"+id), strings.ReplaceAll(toolOut2, "_2", "_"+id))
		}
		return codexReq(codexThread(n), items...)
	}, holds: "Rule Role File Skill"},
	{session: chatSession, req: func(n int, p string, s says, loop bool) string {
		sys := "You are opencode.\n<available_skills>" + s.skill + "</available_skills>\n"
		if s.file != "" {
			sys += "Instructions from: /h/AGENTS.md\n" + s.file + "\n"
		}
		msgs := []string{chatSysMsg(sys + "Today's date: " + s.date + "\n<env>\n</env>"), chatUser(p)}
		if loop {
			msgs = append(msgs, fmt.Sprintf(`{"role":"assistant","content":"","tool_calls":[{"id":"call_%d","type":"function","function":{"name":"bash","arguments":"{}"}}]}`, n),
				fmt.Sprintf(`{"role":"tool","tool_call_id":"call_%d","content":"a.txt"}`, n))
		}
		return chatReq("glm", msgs...)
	}, holds: "File Skill"},
}

// play runs turns, one for each of steps, and returns the bodies that went to
// the vendor: each turn's first request and its second, in its tool loop.
func (l instructedLayout) play(t *testing.T, steps []says) [][2]string {
	t.Helper()
	src := newSource()
	var out [][2]string
	for i, s := range steps {
		n := i + 1
		id, p, from := fmt.Sprintf("t%d", n), turnPrompt(n), ""
		if i > 0 {
			from = fmt.Sprintf("t%d", i)
		}
		src.addTurn(id, p, from)
		ft := src.turns[id]
		ft.budget = l.share
		src.turns[id] = ft
		if s.how == "ran" {
			src.order = src.order[1:]
			src.addRan(id, "/cost", "nothing yet")
			ran := src.turns[id]
			ran.from = from
			src.turns[id] = ran
			out = append(out, [2]string{})
			continue
		} else if s.how == "stopped" {
			src.setEnd(id, store.TurnEnd{Closed: true, ExitCode: intp(143), Stopped: true})
			out = append(out, [2]string{})
			continue
		}
		r := l.newR(src) // no memory of the turns before it, as a runner that restarted
		sent := [2]string{l.req(n, p, s, false), l.req(n, p, s, true)}
		if i > 0 {
			for k := range sent {
				rw := r.Rewrite("s", id, []byte(sent[k]), allBetas)
				if rw.Body == nil {
					t.Fatalf("%s t%d: not spliced: %+v", l.name, n, rw.Events)
				}
				sent[k] = string(rw.Body)
			}
		}
		l.add(t, src, id, "x-"+id, sent[1], n)
		if s.how == "compacted" {
			fresh := mustElements(t, field(json.RawMessage(l.req(n, p, s, false)), l.key))
			conv := []string{`{"role":"user","content":"Summary"}`, string(fresh[1])}
			switch l.name {
			case "codex":
				conv = nil
				for _, it := range fresh {
					conv = append(conv, string(it))
				}
				conv = append(conv, `{"type":"compaction","encrypted_content":"QQ=="}`)
			case "opencode":
				conv = []string{string(fresh[0]), chatUser("Summary")}
			}
			req, ok := setField(json.RawMessage(l.req(n, p, s, false)), l.key, joinArray(mustRaw(conv)))
			if !ok {
				t.Fatal("the compacted request")
			}
			rw := src.through(t, r, id, "y-"+id, string(req), func(sent string) { l.add(t, src, id, "y-"+id, sent, n) })
			if !judgedCompacted(rw) {
				t.Fatalf("%s t%d: not judged compacted, so this is not the case under test: %+v", l.name, n, rw.Events)
			}
		}
		src.setEnd(id, store.TurnEnd{Closed: true, ExitCode: intp(0)})
		out = append(out, sent)
	}
	return out
}

var given = says{rule: "Rule one.", role: "Role one.", file: "File one.", memory: "Memo one.", skill: "Skill one.", date: "2027-01-02", perm: "read-only"}

// with is given with one of its values changed.
func with(f func(s *says)) says {
	s := given
	f(&s)
	return s
}

// alone plays steps and looks through each whole request: what its turn was
// given is there once, and nothing else any turn was. It answers the requests.
func (l instructedLayout) alone(t *testing.T, name string, steps []says) [][2]string {
	t.Helper()
	all := []string{"Rule one.", "Rule two.", "Role one.", "Role two.", "File one.", "File two.", "Memo one.", "Memo two.", "Skill one.", "Skill two."}
	sent := l.play(t, steps)
	for i, now := range steps {
		want := strings.Join([]string{now.rule, now.role, now.file, now.memory, now.skill}, "\n")
		for k, b := range sent[i] {
			for _, text := range all {
				if b == "" || !strings.Contains(l.holds, strings.Fields(text)[0]) {
					continue
				}
				n := 0
				if strings.Contains(want, text) {
					n = 1
				}
				if got := strings.Count(b, text); got != n {
					t.Errorf("%s, %s, turn %d, request %d: %q is there %d times, want %d", name, l.name, i+1, k+1, text, got, n)
				}
			}
		}
	}
	return sent
}

// Every request of every turn holds what this turn was given, once, and
// nothing any other turn was: for each kind of instruction, changed, removed,
// put back, or there for the first time.
func TestEachTurnsInstructionsAlone(t *testing.T) {
	kinds := map[string]func(s *says) *string{
		"rule": func(s *says) *string { return &s.rule }, "role": func(s *says) *string { return &s.role },
		"file": func(s *says) *string { return &s.file }, "memory": func(s *says) *string { return &s.memory },
		"skill": func(s *says) *string { return &s.skill },
	}
	for kind, of := range kinds {
		first := given
		one := *of(&first)
		two := strings.Replace(one, "one", "two", 1)
		for name, values := range map[string][]string{
			"changed":       {one, two, two},
			"removed":       {one, "", ""},
			"put back":      {one, two, one, one},
			"gone and back": {one, "", one, one},
			"new":           {"", one, one},
			"each turn":     {one, two, one, two, ""},
		} {
			for _, l := range instructedLayouts {
				var steps []says
				for _, v := range values {
					steps = append(steps, with(func(s *says) { *of(s) = v }))
				}
				l.alone(t, kind+" "+name, steps)
			}
		}
	}
}

// A session in which nothing changes sends byte for byte what the code before
// sent (59161cc7, where these sums were made), so the vendor's cache holds.
func TestAnUnchangedSessionKeepsItsBytes(t *testing.T) {
	for i, want := range []string{"2a68176f3b0a3d0bba51c19a928d2cd3efeda77e6ec975fc4052667ea2fc42db", "58c0e55ea92ac2cb80a5a9d2bb0c34a14f1fad16c3a8b21228dd45d57ca53ecb", "93f0282c6e47036b4de73e31b1817c526f0cc46c8507b1cedfeb3963fdb0e370"} {
		l := instructedLayouts[i]
		h := sha256.New()
		for _, sent := range l.play(t, []says{given, given, given, given}) {
			h.Write([]byte(sent[0] + "\n" + sent[1] + "\n"))
		}
		if got := hex.EncodeToString(h.Sum(nil)); got != want {
			t.Errorf("%s: %s, want %s", l.name, got, want)
		}
	}
}

// A fact that changed is no instruction: the newest goes before the prompt, the
// older one stays where it was said, and so does all before it, for the cache.
// OpenCode's date stays as its session began.
func TestAChangedFactKeepsTheHistory(t *testing.T) {
	for _, l := range instructedLayouts {
		next := with(func(s *says) { s.date, s.perm = "2027-01-03", "workspace-write" })
		ps := l.play(t, []says{given, next, next})
		for i := 1; i < len(ps); i++ {
			before, now := mustElements(t, field(json.RawMessage(ps[i-1][1]), l.key)), mustElements(t, field(json.RawMessage(ps[i][0]), l.key))
			l.prefix(t, fmt.Sprintf("t%d", i+1), before, now, len(before))
			for _, text := range []string{"File one.", "Rule one."} {
				if n := strings.Count(ps[i][0], text); n > 1 {
					t.Errorf("%s t%d: %q is there %d times beside the new fact", l.name, i+1, text, n)
				}
			}
			if n := strings.Count(ps[i][0], "2027-01-03") + strings.Count(ps[i][0], "workspace-write"); l.name == "codex" && n != 2 {
				t.Errorf("codex t%d: the new date and sandbox are there %d times, want each once", i+1, n)
			}
		}
	}
}

// A change costs the cache what came after the last change, not the whole
// session: the second change of CLAUDE.md or of a rule leaves every message
// before the turn of the first as it was, with a breakpoint of Claude Code's
// request where that ends.
func TestASecondChangeKeepsWhatIsBeforeTheFirst(t *testing.T) {
	two := with(func(s *says) { s.rule, s.file = "Rule two.", "File two." })
	three := with(func(s *says) { s.rule, s.file = "Rule three.", "File three." })
	for _, l := range instructedLayouts[:2] {
		ps := l.play(t, []says{given, given, given, two, two, three})
		msgs := func(b string) []json.RawMessage { return mustElements(t, field(json.RawMessage(b), l.key)) }
		first := msgs(ps[3][0])
		at := -1 // where turn 4 put its own
		for i, m := range first {
			if strings.Contains(string(m), "two.") && at < 0 {
				at = i
			}
		}
		if at < 10 {
			t.Fatalf("%s: turn 4's instructions stand at message %d, not with its prompt", l.name, at)
		}
		last := msgs(ps[5][0])
		l.prefix(t, "turn 6 after turn 4", first[:at], last, at)
		if l.name == "claude" && (field(mustElements(t, field(last[at-1], "content"))[0], "cache_control") == nil || strings.Count(ps[5][0], `"cache_control"`) > maxBreakpoints) {
			t.Errorf("no breakpoint on the last message the cache still holds: %s", last[at-1])
		}
	}
}

// Claude Code's skills: a resumed process tells of a new or changed one after
// the prompt, and so does own replay. One that did not change is told once.
func TestANewSkillIsTold(t *testing.T) {
	l := instructedLayouts[0]
	ps := l.play(t, []says{with(func(s *says) { s.skill = "" }), given, given})
	for i, b := range []string{ps[1][0], ps[1][1], ps[2][0]} {
		if strings.Count(b, `available for use with the Skill tool:\n\n- draw: Skill one.`) != 1 || strings.Count(b, "- review: Review") != 1 {
			t.Errorf("request %d: the new skill is not told once, alone: %s", i, field(json.RawMessage(b), "messages"))
		}
	}
}

// A session of 0.8.2 and before holds old copies beside the newer ones, and a
// session a tool resumed itself its own words on a change. Nothing is
// converted: the next turn carries its own alone.
func TestAnOldSessionFollowsTheRule(t *testing.T) {
	for i, old := range []string{
		`{"role":"user","content":[` + textPart("text", "<system-reminder>\nInstruction files were re-read when this session started; each replaces its earlier copy:\n\nFile two.\n</system-reminder>") + `,` + textPart("text", turnPrompt(1)) + `]}`,
		userItem("x", "# AGENTS.md instructions\nFile two.", "agents_md.instructions"),
	} {
		l := instructedLayouts[i]
		src := newSource()
		src.addTurn("t1", turnPrompt(1), "")
		req := l.req(1, turnPrompt(1), given, true)
		if l.name == "claude" {
			req = strings.Replace(req, `"messages":[`, `"messages":[{"role":"user","content":[`+textPart("text", "<system-reminder>\nFile one.\n</system-reminder>")+`,`+textPart("text", "hi")+`]},{"role":"assistant","content":[{"type":"text","text":"yes"}]},`+old+`,{"role":"assistant","content":[{"type":"text","text":"ok"}]},`, 1)
		} else {
			req = strings.Replace(req, prompt("p1", turnPrompt(1)), prompt("p0", "hi")+`,`+answer2+`,`+old+`,`+devItem("y", "Rule two.", "generic.developer_instructions")+`,`+prompt("p1", turnPrompt(1)), 1)
		}
		l.add(t, src, "t1", "x1", req, 1)
		src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
		src.addTurn("t2", turnPrompt(2), "t1")
		now := with(func(s *says) { s.file, s.rule, s.role = "File three.", "", "" })
		rw := l.newR(src).Rewrite("s", "t2", []byte(l.req(2, turnPrompt(2), now, false)), allBetas)
		got := string(rw.Body)
		if strings.Count(got, "File three.") != 1 || strings.Contains(got, "File one.") || strings.Contains(got, "File two.") || strings.Contains(got, "Rule ") {
			t.Errorf("%s: %s", l.name, got)
		}
	}
}

// The same where the history is not the last turn's request as it was: over the
// budget, where its oldest turns go into AgentBus's summary, and all but the
// newest do; after a turn that was stopped before its first model call; and
// after a first turn that needed no model, such as /cost.
func TestEachTurnsInstructionsAloneInAChangedHistory(t *testing.T) {
	two := with(func(s *says) {
		s.rule, s.role, s.file, s.memory, s.skill = "Rule two.", "Role two.", "File two.", "Memo two.", "Skill two."
	})
	none := says{date: given.date, perm: given.perm}
	how := func(s says, how string) says { s.how = how; return s }
	for _, l := range instructedLayouts {
		for _, share := range []float64{0.01, 0.0035, 0.0001} {
			l := l
			l.share = share
			sent := l.alone(t, fmt.Sprintf("budget %v", share), []says{given, given, given, given, given, two, two, none, none, given, two, two})
			if last := sent[len(sent)-1][0]; share < 0.001 && strings.Contains(last, turnPrompt(1)+`"`) {
				t.Errorf("%s: a budget of %v shortened nothing: the test proves nothing", l.name, share)
			}
		}
		l.alone(t, "stopped", []says{given, how(two, "stopped"), none, how(given, "stopped"), two, two})
		l.alone(t, "no model first", []says{how(given, "ran"), two, two, given, none})
		l.alone(t, "no model between", []says{given, how(two, "ran"), two, how(none, "ran"), none, given})
		l.alone(t, "compacted", []says{given, how(given, "compacted"), two, how(two, "compacted"), none, given})
	}
}

// A prompt that names an image: Claude Code puts the image in front of what
// instructs, so a look at the leading reminders alone finds no CLAUDE.md there.
// The turn would lose it, and the next would hold it twice.
func TestInstructionsBehindAnImage(t *testing.T) {
	l := instructedLayouts[0]
	two := with(func(s *says) { s.file, s.memory = "File two.", "Memo two." })
	image := func(s says) says { s.image = true; return s }
	sent := l.alone(t, "image", []says{given, image(given), given, image(two), two, image(given), given})
	first := mustElements(t, field(json.RawMessage(sent[0][1]), l.key))
	l.prefix(t, "an image changes no history", first, mustElements(t, field(json.RawMessage(sent[1][0]), l.key)), len(first))
	l.alone(t, "image first", []says{image(given), given, two, two})
	l.share = 0.0035
	l.alone(t, "image first, over the budget", []says{image(given), given, given, given, image(given), given, two, image(two), two})
}

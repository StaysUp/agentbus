//go:build integration

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/packages/packagestest"
)

// fakeCompose is ABTEST_FAKE_COMPOSE=1: one model call made as the real tool
// makes it from what it was given now, its flags and the files of its home, in
// the layouts read off a local listener on 2027-01-02 (Claude Code 2.1.358,
// codex-cli 0.164.0, OpenCode 2.1.1). Resumed, it puts its conversation in
// front, and tells of a file that changed as the tool does; codex's keeps the
// developer_instructions it began with, as its own does.
func fakeCompose() {
	args := os.Args[1:]
	prompt := args[len(args)-1]
	home := os.Getenv("HOME")
	dir := func(env, rest, under string) string {
		if d := os.Getenv(env); d != "" {
			return filepath.Join(d, rest)
		}
		return filepath.Join(home, under)
	}
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	after := func(flag string) string {
		if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	var conf string
	read := func(p string) string { b, _ := os.ReadFile(filepath.Join(conf, p)); return string(b) }
	// kept is the tool's own conversation: its items, and the files it told.
	type kept struct {
		Items []json.RawMessage
		Files string
	}
	var was kept
	id := ""
	open := func(resume string) {
		id = resume
		if id == "" {
			n := time.Now().UnixNano()
			id = fmt.Sprintf("0b5b9a7e-1111-4222-8333-%012x", n&0xffffffffffff)
			if os.Getenv("OPENCODE_CONFIG_CONTENT") != "" {
				id = fmt.Sprintf("ses_%012xComposedFake00", n&0xffffffffffff)
			}
			return
		}
		b, err := os.ReadFile(filepath.Join(conf, "conversation-"+id))
		if err != nil || json.Unmarshal(b, &was) != nil {
			fmt.Fprintln(os.Stderr, "no such conversation")
			os.Exit(1)
		}
	}
	keep := func(items ...string) []string {
		var all []string
		for _, it := range was.Items {
			all = append(all, string(it))
		}
		all = append(all, items...)
		return all
	}
	save := func(files string, items []string, reply string) {
		k := kept{Files: files}
		for _, it := range append(slices.Clone(items), reply) {
			k.Items = append(k.Items, json.RawMessage(it))
		}
		b, _ := json.Marshal(k)
		if err := os.WriteFile(filepath.Join(conf, "conversation-"+id), b, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "its conversation is not kept:", err)
			os.Exit(1)
		}
	}
	part := func(kind, text string) string { return `{"type":"` + kind + `","text":` + q(text) + `}` }

	switch {
	case os.Getenv("OPENCODE_CONFIG_CONTENT") != "":
		conf = dir("XDG_CONFIG_HOME", "opencode", ".config/opencode")
		open(after("--session"))
		sys := "You are opencode.\n<available_skills>\n" + read("skills/draw/SKILL.md") + "</available_skills>\n"
		if f := read("AGENTS.md"); f != "" {
			sys += "Instructions from: " + filepath.Join(conf, "AGENTS.md") + "\n" + f + "\n"
		}
		sys += "Today's date: Sat Jan 02 2027\n<env>\n</env>"
		msgs := keep(`{"role":"user","content":` + q(prompt) + `}`)
		fakeOpencodeCall(`{"model":"z-ai/glm-5.3-flash","messages":[{"role":"system","content":` + q(sys) + `},` + strings.Join(msgs, ",") +
			`],"tools":[{"type":"function","function":{"name":"bash","parameters":{"type":"object"}}}],"stream":true,"stream_options":{"include_usage":true}}`)
		save("", msgs, `{"role":"assistant","content":"Noted: kiwi."}`)
		fmt.Printf(`{"type":"step_start","sessionID":"%s"}`+"\n", id)

	case slices.Contains(args, "exec"):
		conf = dir("CODEX_HOME", "", ".codex")
		resume := ""
		if slices.Contains(args, "resume") {
			resume = args[len(args)-2]
		}
		open(resume)
		os.Setenv("ABTEST_FAKE_THREAD", id)
		own := ""
		for _, a := range args {
			if v, ok := strings.CutPrefix(a, "developer_instructions="); ok && json.Unmarshal([]byte(v), &own) != nil {
				os.Exit(1)
			}
		}
		item := func(role string, kinds []string, texts ...string) string {
			var ks, ps []string
			for i, t := range texts {
				if t != "" {
					ks, ps = append(ks, q(kinds[i])), append(ps, part("input_text", t))
				}
			}
			return fmt.Sprintf(`{"type":"message","id":"msg_%d","role":"%s","content":[%s],"internal_chat_message_metadata_passthrough":{"content_item_kinds":[%s]}}`,
				time.Now().UnixNano(), role, strings.Join(ps, ","), strings.Join(ks, ","))
		}
		agents, skills := "", "<skills_instructions>\n"+read("skills/draw/SKILL.md")+"</skills_instructions>"
		if f := read("AGENTS.md"); f != "" {
			agents = "# AGENTS.md instructions\n" + f
		}
		var items []string
		switch {
		case resume == "":
			items = append(items, `{"type":"additional_tools","id":"tools-`+id+`","role":"developer","tools":[{"type":"custom","name":"exec"}]}`,
				item("developer", []string{"model.base_instructions"}, "You are codex."),
				item("developer", []string{"generic.developer_instructions", "host_skills.instructions", "permissions.instructions"}, own, skills, "Sandbox: read-only"),
				item("user", []string{"agents_md.instructions", "environments.environment_context"}, agents, "<environment_context>2027-01-02</environment_context>"))
		case was.Files != agents+skills:
			items = append(items, item("developer", []string{"host_skills.instructions"}, skills),
				item("user", []string{"agents_md.instructions"}, "These AGENTS.md instructions replace all previously provided AGENTS.md instructions.\n"+agents))
		}
		items = keep(append(items, item("user", []string{"user.text"}, prompt))...)
		fakeCodexCall(`{"model":"gpt-x","stream":true,"store":false,"prompt_cache_key":"` + id + `","client_metadata":{"thread_id":"` + id + `"},"input":[` + strings.Join(items, ",") + `]}`)
		save(agents+skills, items, `{"type":"message","id":"msg_r","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}`)
		fmt.Printf(`{"type":"thread.started","thread_id":"%s"}`+"\n", id)

	default:
		conf = dir("CLAUDE_CONFIG_DIR", "", ".claude")
		open(after("--resume"))
		files := ""
		for _, f := range []string{"CLAUDE.md", "projects/p/memory/MEMORY.md"} {
			if b := read(f); b != "" {
				files += "\nContents of " + filepath.Join(conf, f) + ":\n\n" + b + "\n"
			}
		}
		var blocks []string
		switch {
		case len(was.Items) == 0 && files != "":
			blocks = append(blocks, part("text", "<system-reminder>\nCodebase and user instructions are shown below.\n"+files+"</system-reminder>\n"))
		case len(was.Items) > 0 && was.Files != files:
			blocks = append(blocks, part("text", "<system-reminder>\nInstruction files were re-read when this session started; these differ from their earlier copies:\n"+files+"</system-reminder>\n"))
		}
		blocks = append(blocks, part("text", prompt))
		msgs := keep(`{"role":"user","content":[` + strings.Join(blocks, ",") + `]}`)
		fakeClaudeCallAfter(`{"model":"claude-x","max_tokens":100,"system":[{"type":"text","text":"You are Claude Code."},{"type":"text","text":` + q(after("--append-system-prompt")+" ") +
			`,"cache_control":{"type":"ephemeral"}}],"messages":[` + strings.Join(msgs, ",") + `],"tools":[{"name":"Bash","input_schema":{"type":"object"}}],"stream":true}`)
		save(files, msgs, `{"role":"assistant","content":[{"type":"text","text":"Noted: kiwi."}]}`)
		fmt.Printf(`{"type":"result","session_id":"%s"}`+"\n", id)
	}
}

// What instructs an agent is its turn's own, with control and a runner two
// processes, for the three formats, with own replay on and off: the rules above
// it, its role, its tool's instruction file, and its memory index or a skill are
// each set, changed, removed and put back between the turns of one session. The
// whole request the vendor gets is searched: what holds now is there once, and
// nothing of an earlier turn is. With own replay off, a file is the tool's own
// affair (it says the new one replaces the old), so only the new one is looked
// for; a rule or a role is ours either way.
func TestXProcEachTurnIsInstructedByItsOwnAlone(t *testing.T) {
	t.Parallel()
	for _, h := range []struct {
		name, file, other, config string
		fields                    map[string]any
		home                      string // agent: its files are control's; person: the machine's own
		told                      bool   // the rules and the role are in the turn's message
	}{
		{name: "claude", file: "CLAUDE.md", other: "projects/p/memory/MEMORY.md", config: ".claude", home: "agent", fields: map[string]any{"access": "subscription"}},
		{name: "codex", file: "AGENTS.md", other: "skills/draw/SKILL.md", config: ".codex", home: "person", fields: map[string]any{"access": "subscription"}},
		{name: "opencode", file: "AGENTS.md", other: "skills/draw/SKILL.md", config: ".config/opencode", home: "agent", told: true,
			fields: map[string]any{"access": "openrouter", "model": "z-ai/glm-5.3-flash", "key_env": "AB_TEST_OR_KEY"}},
	} {
		for _, replay := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s replay=%v", h.name, replay), func(t *testing.T) {
				t.Parallel()
				var mu sync.Mutex
				var bodies []string
				reply := map[string]string{"claude": streamedReply, "codex": codexStream, "opencode": opencodeStreamedReply}[h.name]
				vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					b, _ := io.ReadAll(r.Body)
					mu.Lock()
					bodies = append(bodies, string(b))
					mu.Unlock()
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, reply)
				}))
				t.Cleanup(vendor.Close)
				x := startServerEnv(t, []string{"AGENTBUS_TEST_UPSTREAM=" + vendor.URL, "AGENTBUS_TEST_CHATGPT_UPSTREAM=" + vendor.URL, "AGENTBUS_TEST_OPENROUTER_UPSTREAM=" + vendor.URL + "/api"})
				x.setModelKey("openrouter", testORKey)
				home := realTemp(t)
				x.setAgentEnv("ABTEST_FAKE_COMPOSE=1", "ABTEST_FAKE_MACHINE_LOGIN="+fakeSubscription, "HOME="+home, "CODEX_HOME=", "CLAUDE_CONFIG_DIR=", "XDG_CONFIG_HOME=")
				x.runnerArgs = append(x.runnerArgs, fmt.Sprintf("-replay=%v", replay))
				conf := filepath.Join(home, h.config)
				if err := os.MkdirAll(conf, 0o700); err != nil {
					t.Fatal(err)
				}
				x.addRunner("far", realTemp(t))
				f := x.folders()[0]
				team, teamKey := keyBelow(t, x, x.tok, "team")
				fields := func(role string) map[string]any {
					m := maps.Clone(h.fields)
					m["harness"], m["name"], m["mode"], m["home"], m["description"] = h.name, "Builder", "direct", h.home, role
					return m
				}
				code, raw := doAs(t, x, teamKey, "POST", "/api/v0/agents", packagestest.Fields(fields("Role one.")))
				var agent struct{ ID string }
				if code != 201 || json.Unmarshal(raw, &agent) != nil {
					t.Fatalf("the agent: %d %s", code, raw)
				}
				if h.home == "agent" {
					conf = filepath.Join(x.runnerHomes["far"], "work", "homes", "agents", agent.ID, h.config)
				}
				put := func(path, text string) {
					t.Helper()
					if ofControl := h.home == "agent" && !strings.HasPrefix(path, "projects/"); ofControl && text == "" {
						x.removeFile(agent.ID, path)
						return
					} else if ofControl {
						x.putFile(agent.ID, path, text)
						return
					}
					p := filepath.Join(conf, path)
					if text == "" {
						if err := os.Remove(p); err != nil {
							t.Fatal(err)
						}
						return
					}
					if os.MkdirAll(filepath.Dir(p), 0o700) != nil || os.WriteFile(p, []byte(text), 0o600) != nil {
						t.Fatalf("write %s", path)
					}
				}
				set := map[string]func(string){
					"Rule": func(text string) {
						var k struct{ Version int }
						if code, raw := x.get("/api/v0/keys/" + team); code != 200 || json.Unmarshal(raw, &k) != nil {
							t.Fatalf("the key: %d %s", code, raw)
						}
						if code, raw := x.do("PATCH", "/api/v0/keys/"+team, map[string]any{"version": k.Version, "rules": text}); code != 200 {
							t.Fatalf("its rules: %d %s", code, raw)
						}
					},
					"Role": func(text string) {
						if code, raw := doAs(t, x, teamKey, "PUT", "/api/v0/agents/"+agent.ID, fields(text)); code != 200 {
							t.Fatalf("its role: %d %s", code, raw)
						}
					},
					"File":  func(text string) { put(h.file, text) },
					"Other": func(text string) { put(h.other, text) },
				}
				kinds := []string{"Rule", "Role", "File", "Other"}
				now := map[string]string{}
				session, n := "", 0
				turn := func(what string) {
					t.Helper()
					n++
					body := map[string]any{"session": session, "prompt": fmt.Sprintf("prompt %d", n)}
					if session == "" {
						body = map[string]any{"folder_ref": f.Ref, "agent": agent.ID, "prompt": "prompt 1"}
					}
					mu.Lock()
					before := len(bodies)
					mu.Unlock()
					code, st := x.startTurnX(body)
					if code/100 != 2 {
						t.Fatalf("%s: %d %+v", what, code, st)
					}
					x.waitTurnEnd(st.Turn, "completed")
					session = st.Session
					mu.Lock()
					sent := slices.Clone(bodies[before:])
					mu.Unlock()
					if len(sent) != 1 {
						t.Fatalf("%s: the vendor got %d requests, want 1", what, len(sent))
					}
					if replay && n > 1 && !strings.Contains(sent[0], "prompt 1") {
						t.Errorf("%s: the request holds no history: %s", what, sent[0])
					}
					for _, k := range kinds {
						ours := k == "Rule" || k == "Role"
						where := sent[0]
						if h.told && ours && !replay {
							// The tool's own conversation holds what each message
							// told: the newest says it alone holds now.
							where = where[strings.LastIndex(where, "Only these rules"):]
						}
						for _, v := range []string{" one.", " two."} {
							want := 0
							if now[k] == k+v {
								want = 1
							}
							got := strings.Count(where, k+v)
							if !replay && !ours {
								if want == 1 && got == 0 {
									t.Errorf("%s: %q is not in the request", what, k+v)
								}
								continue
							}
							if got != want {
								t.Errorf("%s: %q is in the request %d times, want %d", what, k+v, got, want)
							}
						}
					}
				}
				// The last is there from the second turn on: the agent's first turn
				// makes its home, where its memory is.
				for i, k := range kinds {
					if i == len(kinds)-1 {
						turn("all but one set")
					}
					now[k] = k + " one."
					set[k](now[k])
				}
				turn("all set")
				turn("nothing changed")
				for _, k := range kinds {
					for _, step := range [][2]string{{"changed", k + " two."}, {"removed", ""}, {"put back", k + " one."}} {
						now[k] = step[1]
						set[k](step[1])
						turn(k + " " + step[0])
					}
				}
				turn("nothing changed since")
			})
		}
	}
}

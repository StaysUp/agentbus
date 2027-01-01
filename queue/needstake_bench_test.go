package queue

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
)

// BenchmarkTake200 is the choice of a take (takeSQL) over 200 queued turns of
// 20 agents, each with a long role. The first may be taken, or all of them
// wait and each is asked about at every poll: with no needs, behind another
// rule, and with needs the runner's machine does not meet.
func BenchmarkTake200(b *testing.B) {
	const met = `{"package":"p","version":1,"needs":[{"os":"linux","how":"h"},{"name":"claude","version":">=2.1.300 <3","how":"h"}]}`
	for _, c := range []struct{ name, from, own string }{
		{"no needs", `{"package":"p","version":1}`, ""},
		{"no needs, all wait", `{"package":"p","version":1}`, ""},
		{"met", met, ""},
		{"own met", `{"package":"p","version":1}`, `[{"os":"linux","how":"h"},{"name":"claude","version":">=2.1.300 <3","how":"h"}]`},
		{"own unmet, all wait", met, `[{"os":"darwin","how":"h"}]`},
		{"unmet, all wait", `{"package":"p","version":1,"needs":[{"os":"darwin","how":"h"},{"name":"claude","version":">=2.1.300 <3","how":"h"}]}`, ""},
	} {
		b.Run(strings.NewReplacer(", ", "_", " ", "_").Replace(c.name), func(b *testing.B) {
			q, err := openRooted(b.TempDir()+"/jobs.db", nil, "own_0123456789abcdef")
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { q.Close() })
			caps := &Capabilities{OS: "linux", Machine: "con_00000000000000aa", Wall: testWall(), Scratch: true}
			for _, n := range []string{"agy", "claude", "codex", "opencode"} {
				caps.CLIs = append(caps.CLIs, harness.Report{Name: n, Installed: true, Version: "2.1.353", Login: harness.LoginUnknown})
			}
			waits := strings.HasSuffix(c.name, "wait")
			r, err := q.RegisterRunner(DefaultTeam, "r", nil, "h", caps)
			if err != nil {
				b.Fatal(err)
			}
			role := strings.Repeat("role ", 3000)
			// A turn no machine can run is refused when it is asked for, so the
			// agents that wait are given their needs after their turns are queued.
			from := c.from
			own := c.own
			if waits && strings.HasPrefix(c.name, "unmet") {
				from = met
			}
			if waits && strings.HasPrefix(c.name, "own") {
				own = ""
			}
			ownField := ""
			if own != "" {
				ownField = `,"needs":` + own
			}
			for i := range 20 {
				id := fmt.Sprintf("a_%016d", i)
				if _, err := q.AddAgent(id, json.RawMessage(`{"id":"`+id+`","description":"`+role+`","from":`+from+ownField+`}`), policy.Spec{}, agentrow.Change{Keys: []string{id}}); err != nil {
					b.Fatal(err)
				}
			}
			for i := range 200 {
				id := fmt.Sprintf("a_%016d", i%20)
				if _, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", AgentID: ids.AgentID(id), AgentBox: "asker", Machine: "con_00000000000000aa", Folder: "/x", Prompt: "hi"}, Links{}); err != nil {
					b.Fatal(err)
				}
			}
			if c.name == "no needs, all wait" { // held by scratchTake, after needsTake
				if _, err := q.db.Exec(`UPDATE jobs SET spec = json_set(spec, '$.scratch', 'x'); UPDATE runners SET caps = json_remove(caps, '$.scratch')`); err != nil {
					b.Fatal(err)
				}
			}
			if from != c.from {
				if _, err := q.db.Exec(`UPDATE agents SET data = json_set(data, '$.from', json(?))`, c.from); err != nil {
					b.Fatal(err)
				}
			}
			if own != c.own {
				if _, err := q.db.Exec(`UPDATE agents SET data = json_set(data, '$.needs', json(?))`, c.own); err != nil {
					b.Fatal(err)
				}
			}
			kinds, _ := laneFilter(LaneInteractive, 1, caps)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				var id string
				_ = q.takeRow(nil, kinds, takeArgs(r.ID, DefaultTeam, q.now())...).Scan(&id)
				if (id == "") != waits {
					b.Fatalf("%s: took %q", c.name, id)
				}
			}
		})
	}
}

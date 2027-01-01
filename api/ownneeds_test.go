package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// An agent's own needs, through the API: taken beside from and by an edit, held
// to a package need's check, and read with from.needs by ready, why,
// cannot_run_on and a turn's refusal, which names the package only for a need
// of its own list.
func TestAnAgentsOwnNeedsThroughTheAPI(t *testing.T) {
	t.Parallel()
	const mac, box = "con_00000000000000aa", "con_00000000000000bb"
	e := newJobsEnv(t)
	withAgents(t, e)
	servePackage(t, e, "1", `{"runner":[{"os":"linux","how":"Use a Linux machine."}]}`)
	machineWith(t, e.q, "mac", mac, "darwin", "claude 2.1.400")
	machineWith(t, e.q, "box", box, "linux", "claude 2.1.400")
	const on = `[{"name":"always-on","how":"Set the label always-on on the server that stays on."}]`
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"},"name":"Nightly","needs":`+on+`}`)
	if len(ag.Needs) != 1 || ag.Ready || !strings.Contains(ag.Why, "always-on") || len(ag.CannotRunOn) != 2 {
		t.Fatalf("made: %+v", ag)
	}
	for _, no := range ag.CannotRunOn {
		if no.Machine == box && no.Why != "Nightly cannot run on box: it needs always-on, which box does not have. Install always-on there, then set the label always-on on that machine." ||
			no.Machine == mac && !strings.Contains(no.Why, "its package test_role needs Linux") {
			t.Errorf("cannot run on %s: %s", no.Machine, no.Why)
		}
	}
	turn := func(body string) (int, string) {
		return with(t, e, token, "POST", "/api/v0/turns", `{"agent":"`+string(ag.ID)+`","prompt":"hi"`+body+`}`)
	}
	if code, raw := turn(""); code != http.StatusConflict || !strings.Contains(raw, "No machine has always-on, which Nightly needs. ") {
		t.Errorf("a turn no machine has always-on for: %d %s", code, raw)
	}
	if _, err := e.q.SetLabelBy(queue.DefaultTeam, box, "always-on", nil, nil); err != nil {
		t.Fatal(err)
	}
	code, raw := with(t, e, token, "GET", "/api/v0/agents/"+string(ag.ID), "")
	if code != http.StatusOK || !strings.Contains(raw, `"ready":true`) || strings.Contains(raw, `"machine":"`+box+`"`) {
		t.Errorf("once the box is labelled: %d %s", code, raw)
	}
	if code, raw := turn(""); code != http.StatusAccepted {
		t.Errorf("a turn once the box is labelled: %d %s", code, raw)
	}
	edit := func(more string) (int, string) {
		return with(t, e, token, "PUT", "/api/v0/agents/"+string(ag.ID), `{"name":"Nightly","harness":"claude","access":"subscription"`+more+`}`)
	}
	if code, raw := edit(`,"needs":[{"name":"always-on"}]`); code != http.StatusBadRequest || !strings.Contains(raw, "needs[0].how: ") {
		t.Errorf("an edit with a need without how: %d %s", code, raw)
	}
	if code, raw := edit(`,"needs":[{"name":"always-on","how":"h","label":"x"}]`); code != http.StatusBadRequest {
		t.Errorf("an edit with a field a need does not have: %d %s", code, raw)
	}
	if code, raw := edit(""); code != http.StatusOK || !strings.Contains(raw, `"needs":[{"name":"always-on"`) {
		t.Errorf("an edit that leaves needs out keeps them: %d %s", code, raw)
	}
	if code, raw := edit(`,"needs":[]`); code != http.StatusOK || strings.Contains(raw, `"needs":[{"name"`) {
		t.Errorf("an edit that clears them: %d %s", code, raw)
	}
}

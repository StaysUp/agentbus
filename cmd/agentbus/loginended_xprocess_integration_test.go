//go:build integration

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// #933, across processes: the vendor answers a turn on its tool's own login
// with 401. Its runner's gateway records that, and the turn on control says
// which tool, on which machine and how to log in, then what the tool said,
// though the tool's words are none AgentBus knows. The vendor's refusal of the
// last call, which control has too, does not take that sentence's place. A
// plan limit (429) stands in the vendor's words.
func TestXProcALoginThatEndedSaysWhatToDo(t *testing.T) {
	t.Parallel()
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(b), "over the limit") {
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"type":"error","error":{"type":"rate_limit_error","message":"the plan is used up"}}`)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"the token is no good"}}`)
	}))
	t.Cleanup(vendor.Close)
	body := func(text string) string {
		return strconv.Quote(`{"model":"claude-haiku-5-5","messages":[{"role":"user","content":"` + text + `"}]}`)
	}
	x := startServerEnv(t, []string{"AGENTBUS_TEST_UPSTREAM=" + vendor.URL}, "claude")
	x.setAgentEnv("AGENTBUS_TEST_UPSTREAM="+vendor.URL, "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-RUNNER-OWN-LOGIN-FAKE-0123456789",
		"ABTEST_FAKE_AUTH_EXIT=0", `ABTEST_FAKE_BODIES={"*":[`+body("fake turn")+`],"limit":[`+body("over the limit")+`]}`,
		`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","is_error":true,"result":"it could not go on"}`, "ABTEST_FAKE_EXIT=1")
	x.addRunner("r", t.TempDir())
	fs := x.folders()
	for prompt, want := range map[string]string{
		"hi":    "Claude Code's login on r no longer works. Run `claude auth login` there, then send again. Claude Code said: it could not go on",
		"limit": "the plan is used up",
	} {
		code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref, "machine": fs[0].Machine, "prompt": prompt})
		if code/100 != 2 {
			t.Fatalf("%s: %d %+v", prompt, code, st)
		}
		x.waitTurnEnd(st.Turn, "failed")
		_, raw := x.get("/api/v0/turns/" + st.Turn)
		var got struct {
			Turn struct {
				Error string `json:"error"`
			} `json:"turn"`
		}
		if err := json.Unmarshal(raw, &got); err != nil || got.Turn.Error != want {
			t.Errorf("%s: error %q (%v), want %q\n%s", prompt, got.Turn.Error, err, want, raw)
		}
	}
}

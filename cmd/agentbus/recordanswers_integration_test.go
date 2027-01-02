//go:build integration

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/staysup/agentbus/replay"
)

// recordAnswers is what a control on the data folder home, which holds a record
// and no queue, answers about each session of it: every read of the API that
// comes from the record, the event stream from its start to the record's last
// event (what an export reads), and what own replay would send as each turn's
// history. By the read, so two answers are compared one by one.
//
// tools/upgrade080/testdata/makefixture.go.txt runs this same file in the tree of
// the commit before the record's new shape, so keep it to what that tree has.
func recordAnswers(t *testing.T, home string, last int64) map[string]string {
	t.Helper()
	svc, err := startT(t, config{mode: modeServer, home: home, listen: "127.0.0.1:0", logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.stop()
	tok := readToken(t, home)
	out := map[string]string{}
	get := func(path string, v any) {
		t.Helper()
		req, _ := http.NewRequest("GET", "http://"+svc.addr+"/api/v0/"+path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		out[path] = fmt.Sprintf("%d %s", res.StatusCode, b)
		if v != nil {
			if err := json.Unmarshal(b, v); err != nil || res.StatusCode != 200 {
				t.Fatalf("GET %s: %d %v %s", path, res.StatusCode, err, b)
			}
		}
	}
	var sessions struct {
		Sessions []struct{ ID string }
	}
	get("sessions?limit=100", &sessions)
	for _, s := range sessions.Sessions {
		get("sessions/"+s.ID, nil)
		get("sessions/"+s.ID+"/context", nil)
		get("sessions/"+s.ID+"/events", nil)
		get("sessions/"+s.ID+"/events?kind=tool.completed,tool.requested", nil)
		for _, q := range []string{"kiwi", "turn two", "Environment", "no such words"} {
			get("sessions/"+s.ID+"/search?limit=50&q="+url.QueryEscape(q), nil)
		}
		var turns struct {
			Turns []struct {
				ID, Turn string
			}
		}
		get("turns?limit=100&session="+s.ID, &turns)
		for _, tr := range turns.Turns {
			turn := tr.ID + tr.Turn
			if turn == "" {
				t.Fatal("a turn of the list has no id")
			}
			at := "?session=" + s.ID
			for _, what := range []string{"", "/tools", "/record", "/context", "/processes"} {
				get("turns/"+turn+what+at, nil)
			}
			var calls struct {
				Calls []struct{ Exchange string }
			}
			get("turns/"+turn+"/calls"+at, &calls)
			for _, c := range calls.Calls {
				p := "turns/" + turn + "/calls/" + c.Exchange
				get(p+at, nil)
				for _, n := range []int{0, 1, 31, 32, 33, 200} {
					get(fmt.Sprintf("%s/pieces/%d%s", p, n, at), nil)
				}
			}
		}
		w, err := replay.New(svc.store).WhatIf(s.ID, 0.004)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(w)
		out["replay "+s.ID] = string(b)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+svc.addr+"/api/v0/events?after=0&store="+svc.store.ID(), nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var stream strings.Builder
	lines := bufio.NewReader(res.Body)
	if res.StatusCode != 200 {
		t.Fatalf("the stream: %d", res.StatusCode)
	}
	for end, there := fmt.Sprintf("/%d", last), false; ; {
		line, err := lines.ReadString('\n')
		if err != nil {
			t.Fatalf("the stream ended before event %d: %v", last, err)
		}
		if strings.HasPrefix(line, ":") {
			continue // a sign of life, by the clock
		}
		stream.WriteString(line)
		line = strings.TrimSpace(line)
		if there = there || strings.HasPrefix(line, "id: ") && strings.HasSuffix(line, end); there && line == "" {
			break
		}
	}
	out["the stream"] = stream.String()
	return out
}

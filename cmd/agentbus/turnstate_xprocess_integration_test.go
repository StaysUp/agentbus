//go:build integration

package main

import (
	"encoding/json"
	"testing"
)

// sessionState is the state GET /api/v0/sessions/{id} on control shows:
// its latest turn's, read now.
func sessionState(t *testing.T, x *xproc, session string) string {
	t.Helper()
	code, raw := x.get("/api/v0/sessions/" + session)
	var v struct {
		Session struct {
			State string `json:"state"`
		} `json:"session"`
	}
	if code != 200 || json.Unmarshal(raw, &v) != nil {
		t.Fatalf("GET session: %d %s", code, raw)
	}
	return v.Session.State
}

// turnState is the state GET /api/v0/turns/{id} on control gives.
func turnState(t *testing.T, x *xproc, turn string) string {
	t.Helper()
	code, raw := x.get("/api/v0/turns/" + turn)
	var v struct {
		Turn struct {
			State string `json:"state"`
		} `json:"turn"`
	}
	if code != 200 || json.Unmarshal(raw, &v) != nil {
		t.Fatalf("GET turn: %d %s", code, raw)
	}
	return v.Turn.State
}

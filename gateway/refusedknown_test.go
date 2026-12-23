package gateway

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"testing"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/redact"
)

// A call the turn check refuses (no stand-in of its turn) has nothing it
// carries remembered: redact.Known is bounded, so values remembered from
// refused calls would push out what a running turn was handed (reported
// privately 2026-12-17). A call the check takes is remembered as before.
func TestRefusedCallsFillNothingRemembered(t *testing.T) {
	relay := newHop(t, "application/json", anthReply, nil)
	vendor := newHop(t, "application/json", anthReply, nil)
	srv, _, _ := ownGateway(t, anthropic.Adapter{}, "claude", relay, vendor, true)
	before := redact.Known.Bytes()
	var sent []string
	for range 4 {
		b := make([]byte, 2048)
		_, _ = rand.Read(b)
		key := "made-up-" + hex.EncodeToString(b)
		sent = append(sent, key)
		req, _ := http.NewRequest("POST", srv.URL+"/s/s1/t/t_key/v1/messages", nil)
		req.Header.Set("X-Api-Key", key)
		resp, err := rawClient().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("a call with no stand-in: %d, want refused", resp.StatusCode)
		}
	}
	for _, k := range sent {
		if redact.Known.Knows(k) {
			t.Fatal("a value of a refused call was remembered")
		}
	}
	if redact.Known.Bytes() < before {
		t.Fatal("refused calls made the set forget values")
	}
	// The turn's own call, with its stand-in, is remembered.
	if st := ownPost(t, srv, "/s/s1/t/t_key/v1/messages", ownStandIn, anthRequest); st != 200 {
		t.Fatalf("the turn's own call: %d", st)
	}
	if !redact.Known.Knows(ownStandIn) {
		t.Fatal("the stand-in of a call the check took was not remembered")
	}
}

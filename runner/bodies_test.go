package runner

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/store"
)

// A call goes with its top split (protocol 14): the manifest names no whole
// top, only text and the top's large values as pieces, which join to the
// top; the call's own pieces follow, and the manifest goes last.
func TestWireCallSplitsTheTop(t *testing.T) {
	long := `"` + strings.Repeat("l", 2*body.TopInline) + `"`
	top := `{"model":"m","list":[` + long + `,` + long + `]}`
	msg := `{"role":"user","content":"hi"}`
	ps := wireCall(store.CallContext{Vendor: "anthropic", Request: json.RawMessage(top),
		Pieces: []store.Piece{{Kind: body.Message, Label: "user", JSON: json.RawMessage(msg)}}})
	var cm jobs.CallManifest
	if err := json.Unmarshal(ps[len(ps)-1].bytes, &cm); err != nil {
		t.Fatal(err)
	}
	if cm.Top != "" || len(cm.Pieces) != 1 || cm.Pieces[0].Hash != ps[len(ps)-2].hash {
		t.Fatalf("manifest: %+v", cm)
	}
	byHash := map[string][]byte{}
	for _, p := range ps {
		byHash[p.hash] = p.bytes
	}
	var joined []byte
	hashes := 0
	for _, p := range cm.TopParts {
		if p.Hash != "" {
			hashes++
			joined = append(joined, byHash[p.Hash]...)
		} else {
			joined = append(joined, p.Text...)
		}
	}
	if string(joined) != top || hashes != 2 {
		t.Fatalf("the parts join to %s, with %d pieces", joined, hashes)
	}
	// A top whose text is not valid UTF-8 goes whole, as protocol 13 sends
	// it, so control gets it byte for byte.
	bad := `{"model":"m` + "\xff" + `","list":[` + long + `]}`
	wp := wireCall(store.CallContext{Vendor: "anthropic", Request: json.RawMessage(bad)})
	var bm jobs.CallManifest
	if err := json.Unmarshal(wp[len(wp)-1].bytes, &bm); err != nil {
		t.Fatal(err)
	}
	if len(bm.TopParts) != 0 || bm.Top != wp[0].hash || string(wp[0].bytes) != bad {
		t.Fatalf("a top with invalid UTF-8: %+v", bm)
	}
	// The two values, equal, share a hash: attach sends its parts once.
	if len(ps) != 2+1+1 || ps[0].hash != ps[1].hash {
		t.Errorf("%d wire pieces, want the two values, the message and the manifest", len(ps))
	}
}

// A part always fits a batch on its own, with room for a call's names: so
// every piece goes, whatever its size, one part at a time if need be.
func TestAPartFitsABatch(t *testing.T) {
	if n := wireLen(jobs.PartSize) + 64*2; n > MaxRecordBatch/2 {
		t.Fatalf("a part takes %d of a batch's %d bytes", n, MaxRecordBatch)
	}
	if jobs.PartSize*jobs.MaxParts < 64<<20 {
		t.Fatal("the largest piece a gateway keeps has more parts than control takes")
	}
}

//go:build searchbench

package store

// A measure of search on one large session, before and after the index:
//
//	AGENTBUS_SEARCH_BENCH=/a/scratch/folder go test -tags searchbench -run '^$' -bench SearchLargeSession -benchtime 3x ./store
//
// It builds, once, in that folder, a store shaped like a long coordinator
// session (6,721 calls, each request carrying the last 150 messages, a
// reply and a tool result of up to 60 KB a call), never a person's own
// record, and searches it for "old default", which only a few pieces hold.
// Each call and reply also comes as a runner sends it: a manifest piece
// naming the call's pieces, kept with KeepPiece before the call, as control
// keeps what a runner sends. It reports the index's size beside its times.
// Built only with the searchbench tag: it is a measure, not a test.

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
)

const (
	benchCalls  = 6721
	benchWindow = 150
)

var benchWords = strings.Fields(`the a of to and in is it that for on with as was at by this be are from or an
	have not but what all were when we there can more if no out so said up its about into than them could
	only other new some time these two may then do first any my now such like our over man me even most
	made after also did many before must through back years where much your way well down should because
	each just those people how too little state good very make world still own see men work long get here
	between both life being under never day same another know while last might us great since against go
	came right used take three function return error value config default build test file read write`)

func benchText(r *rand.Rand, n int) string {
	var b strings.Builder
	for b.Len() < n {
		w := benchWords[r.IntN(len(benchWords))]
		// "old default" is never made by chance: default never follows old.
		if w == "default" && strings.HasSuffix(b.String(), "old ") {
			continue
		}
		b.WriteString(w)
		b.WriteByte(' ')
	}
	return b.String()
}

func buildBenchStore(b *testing.B, path string) {
	if _, err := os.Stat(path); err == nil {
		return
	}
	tmp := path + ".building"
	_ = os.Remove(tmp)
	s, err := Open(tmp)
	if err != nil {
		b.Fatal(err)
	}
	r := rand.New(rand.NewPCG(7, 11))
	now := time.Unix(1_800_000_000, 0).UTC()
	sys := body.Piece{Kind: body.System, Label: "text", JSON: json.RawMessage(`{"type":"text","text":"` + benchText(r, 20000) + `"}`)}
	var window []body.Piece
	for i := range benchCalls {
		x := fmt.Sprintf("x-%05d", i)
		mark := ""
		if i%1000 == 500 {
			mark = " the old default was kept "
		}
		result, _ := json.Marshal(map[string]any{"role": "user", "content": []any{map[string]any{
			"type": "tool_result", "tool_use_id": "toolu_" + x, "content": benchText(r, 1000+r.IntN(60000)) + mark}}})
		window = append(window, body.Piece{Kind: body.Message, Label: "user", JSON: result})
		if len(window) > benchWindow {
			window = window[len(window)-benchWindow:]
		}
		pieces := append([]body.Piece{sys}, window...)
		// The call's manifest, as a runner sends it (jobs.CallManifest).
		type ref struct {
			Kind  string `json:"kind"`
			Label string `json:"label,omitempty"`
			Hash  string `json:"hash"`
		}
		refs := make([]ref, len(pieces))
		for k, p := range pieces {
			refs[k] = ref{p.Kind, p.Label, p.Hash()}
		}
		m, _ := json.Marshal(map[string]any{"vendor": "anthropic", "time": now, "size": 1,
			"top_parts": []any{map[string]string{"text": `{"model":"claude-opus-5-5"}`}}, "pieces": refs})
		if _, err := s.KeepPiece(body.Piece{JSON: m}.Hash(), m); err != nil {
			b.Fatal(err)
		}
		if err := s.KeepCall(body.Call{Exchange: x, Session: "s_big", Vendor: "anthropic", Time: now,
			Request: body.Request{Top: json.RawMessage(`{"model":"claude-opus-5-5"}`), Pieces: pieces}}); err != nil {
			b.Fatal(err)
		}
		reply, _ := json.Marshal(map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "text", "text": benchText(r, 500+r.IntN(4000))},
			map[string]any{"type": "tool_use", "id": "toolu_" + x, "name": "Bash", "input": map[string]any{"command": benchText(r, 80)}}}})
		if err := s.KeepReply(body.Reply{Exchange: x, Status: 200, Stop: "tool_use", Time: now, Message: reply}); err != nil {
			b.Fatal(err)
		}
		window = append(window, body.Piece{Kind: body.Message, Label: "assistant", JSON: reply})
		for _, e := range []event.Event{
			{ID: "q" + x, Kind: event.ModelRequested, Session: "s_big", Turn: fmt.Sprintf("t_%04d", i/10), Exchange: x, Time: now},
			{ID: "r" + x, Kind: event.ModelResponded, Session: "s_big", Turn: fmt.Sprintf("t_%04d", i/10), Exchange: x, Time: now, Text: "done"},
		} {
			if _, _, err := s.Append(e); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := s.Close(); err != nil {
		b.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		b.Fatal(err)
	}
	_ = os.Rename(tmp+"-wal", path+"-wal")
	_ = os.Rename(tmp+"-shm", path+"-shm")
}

func BenchmarkSearchLargeSession(b *testing.B) {
	dir := os.Getenv("AGENTBUS_SEARCH_BENCH")
	if dir == "" {
		b.Fatal("set AGENTBUS_SEARCH_BENCH to a scratch folder")
	}
	path := filepath.Join(dir, "events.db")
	buildBenchStore(b, path)
	s, err := Open(path)
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	var pieces, bytes int64
	_ = s.r.QueryRow(`SELECT COUNT(*), SUM(size) FROM pieces`).Scan(&pieces, &bytes)
	b.Logf("the store: %d pieces, %d MB", pieces, bytes>>20)
	q := SearchQuery{Session: "s_big", Q: "old default", Limit: 50, MaxBytes: SearchPageBytes, MaxScan: SearchScanBytes}
	page := func(b *testing.B) (hits int, next bool) {
		res, err := s.Search(q)
		if err != nil {
			b.Fatal(err)
		}
		return len(res.Hits), res.NextBefore != nil
	}
	// Every page of the session, as an agent reading all its hits would.
	all := func(b *testing.B) int {
		qq, n := q, 0
		for {
			res, err := s.Search(qq)
			if err != nil {
				b.Fatal(err)
			}
			n += len(res.Hits)
			if res.NextBefore == nil {
				return n
			}
			qq.Before = *res.NextBefore
		}
	}
	// A folder left by an earlier run holds a full index: drop it, so the
	// runs without an index measure none.
	if _, err := s.w.Exec(`DROP TABLE IF EXISTS search_index`); err != nil {
		b.Fatal(err)
	}
	if err := s.ensureSearchIndex(); err != nil {
		b.Fatal(err)
	}
	b.Run("no index, first page", func(b *testing.B) {
		for b.Loop() {
			page(b)
		}
	})
	b.Run("no index, every page", func(b *testing.B) {
		for b.Loop() {
			b.ReportMetric(float64(all(b)), "hits")
		}
	})
	// Each round drops the index (another version's mark) and fills it
	// again from the start.
	b.Run("filling the index", func(b *testing.B) {
		for b.Loop() {
			s.mu.Lock()
			if _, err := s.w.Exec(`UPDATE meta SET value = '0 0' WHERE key = 'search_index'`); err != nil {
				b.Fatal(err)
			}
			s.mu.Unlock()
			if err := s.fillSearchIndex(0, 0); err != nil {
				b.Fatal(err)
			}
		}
		var idx, all int64
		_ = s.r.QueryRow(`SELECT COALESCE(SUM(pgsize), 0) FROM dbstat WHERE name LIKE 'search_index%'`).Scan(&idx)
		_ = s.r.QueryRow(`SELECT COALESCE(SUM(pgsize), 0) FROM dbstat`).Scan(&all)
		b.ReportMetric(float64(idx)/1e6, "index-MB")
		b.ReportMetric(float64(all)/1e6, "file-MB")
	})
	b.Run("full index, first page", func(b *testing.B) {
		for b.Loop() {
			page(b)
		}
	})
	b.Run("full index, every page", func(b *testing.B) {
		for b.Loop() {
			b.ReportMetric(float64(all(b)), "hits")
		}
	})
}

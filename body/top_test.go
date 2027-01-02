package body

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func big(c byte) string { return strings.Repeat(string(c), TopInline) }

// A split top joins back byte for byte, white space, escapes and key order
// included, and the skeleton is still JSON.
func TestSplitTopRoundTrip(t *testing.T) {
	long := `"` + big('a') + `"`
	entry := `{"role":"user","text":"` + big('e') + `"}`
	tops := []string{
		`{}`,
		`{"model":"m","max_tokens":10}`,
		`{"model":"m","stream":true,"x":` + long + `}`,
		`{ "a" : [ ` + entry + ` , 1 , "small", ` + entry + ` ] , "b":null }`,
		`{"a":{"b":{"c":[` + entry + `,` + long + `]},"d":` + long + `},"n":12345}`,
		`{"esc":"` + strings.Repeat(`\"\\\u00e9`, TopInline) + `","list":[` + long + `,` + long + `]}`,
		"{\n\t\"a\": [\n\t\t" + entry + "\n\t]\n}",
		`{"arr":[` + strings.Repeat(`1,`, TopInline) + `1]}`,
		`{"num":` + strings.Repeat("1", TopInline) + `}`,
	}
	for _, top := range tops {
		skel, ps := SplitTop([]byte(top))
		if !json.Valid(skel) {
			t.Errorf("skeleton is not JSON: %s", skel)
		}
		at := make([]int, len(ps))
		got := make([][]byte, len(ps))
		for i, p := range ps {
			at[i], got[i] = p.At, p.JSON
			if len(p.JSON) < TopInline {
				t.Errorf("a piece under TopInline: %s", p.JSON)
			}
		}
		back, err := JoinTop(skel, at, got)
		if err != nil || !bytes.Equal(back, []byte(top)) {
			t.Errorf("round trip of %q:\n got %q, %v", top, back, err)
		}
		// TopText joined with the pieces is the top too.
		var b []byte
		for i, text := range TopText(skel, ps) {
			b = append(b, text...)
			if i < len(ps) {
				b = append(b, ps[i].JSON...)
			}
		}
		if !bytes.Equal(b, []byte(top)) {
			t.Errorf("TopText of %q joins to %q", top, b)
		}
	}
}

// The rule: a large string is one piece, a large array's large elements are
// one piece each and its small ones stay, a large object is split by field,
// and small values, numbers and non-objects stay.
func TestSplitTopRule(t *testing.T) {
	long := `"` + big('a') + `"`
	entry := `{"t":"` + big('e') + `"}`
	top := `{"m":"x","s":` + long + `,"l":[` + entry + `,"tiny",` + entry + `],"o":{"k":` + long + `,"j":1}}`
	skel, ps := SplitTop([]byte(top))
	if want := `{"m":"x","s":0,"l":[0,"tiny",0],"o":{"k":0,"j":1}}`; string(skel) != want {
		t.Errorf("skeleton %s, want %s", skel, want)
	}
	want := []string{long, entry, entry, long}
	if len(ps) != len(want) {
		t.Fatalf("%d pieces, want %d", len(ps), len(want))
	}
	for i := range ps {
		if string(ps[i].JSON) != want[i] || skel[ps[i].At] != Placeholder {
			t.Errorf("piece %d: %s at %d", i, ps[i].JSON, ps[i].At)
		}
	}
	// Two equal entries share one hash, so the store keeps them once.
	if ps[1].Hash() != ps[2].Hash() {
		t.Error("equal entries hash apart")
	}
	// An array's element of TopWhole or more that is an object is split by
	// the same rule, so a list inside it is kept entry by entry; one under
	// TopWhole is one piece.
	var list []string
	for range TopWhole / len(entry) {
		list = append(list, entry)
	}
	inner := `{"v":1,"l":[` + strings.Join(list, ",") + `,` + entry + `]}`
	skel, ps = SplitTop([]byte(`{"g":[` + inner + `],"h":[{"v":1,"l":[` + entry + `]}]}`))
	if want := `{"g":[{"v":1,"l":[` + strings.Repeat(`0,`, len(list)) + `0]}],"h":[0]}`; string(skel) != want {
		t.Errorf("nested skeleton %s, want %s", skel, want)
	}
	if n := len(ps); n != len(list)+2 {
		t.Errorf("%d nested pieces, want %d", n, len(list)+2)
	}
	for _, top := range []string{`[` + long + `]`, long, `not json ` + long, ``} {
		if s, ps := SplitTop([]byte(top)); string(s) != top || ps != nil {
			t.Errorf("%q was split: %s %d", top, s, len(ps))
		}
	}
}

// Any JSON object splits and joins back byte for byte (go test -fuzz
// FuzzSplitTop to search further than the seeds).
func FuzzSplitTop(f *testing.F) {
	long := `"` + big('a') + `"`
	f.Add(`{"a":[` + long + `,{"b":` + long + `}]}`)
	f.Add(`{"a":"` + strings.Repeat(`"`, TopInline) + `"}`)
	f.Add(`{"k":` + long + `}  `)
	f.Fuzz(func(t *testing.T, top string) {
		skel, ps := SplitTop([]byte(top))
		at := make([]int, len(ps))
		got := make([][]byte, len(ps))
		for i, p := range ps {
			at[i], got[i] = p.At, p.JSON
		}
		back, err := JoinTop(skel, at, got)
		if err != nil || string(back) != top {
			t.Fatalf("round trip of %q: %q %v", top, back, err)
		}
		if len(ps) > 0 && !json.Valid(skel) {
			t.Fatalf("skeleton is not JSON: %q", skel)
		}
	})
}

// An offset that is no placeholder, or offsets that fall back, are refused.
func TestJoinTopRefusesBadOffsets(t *testing.T) {
	skel := []byte(`{"a":0,"b":0}`)
	for _, at := range [][]int{{1, 11}, {5, 5}, {11, 5}, {5, 99}} {
		if _, err := JoinTop(skel, at, [][]byte{[]byte(`1`), []byte(`2`)}); err == nil {
			t.Errorf("offsets %v joined", at)
		}
	}
	if _, err := JoinTop(skel, []int{5}, nil); err == nil {
		t.Error("a count mismatch joined")
	}
	if b, err := JoinTop(skel, []int{5, 11}, [][]byte{[]byte(`"x"`), []byte(`[2]`)}); err != nil || string(b) != `{"a":"x","b":[2]}` {
		t.Errorf("join: %s %v", b, err)
	}
}

// CutFields takes out the named fields of the object itself, and no other: not
// a short one, one of the same name deeper down, or a value that is a name.
// Put back, every byte is as it was.
func TestCutFields(t *testing.T) {
	long := `"` + strings.Repeat(`v\"},`, 10) + `"`
	for _, tc := range []struct{ obj, want string }{
		{`{"a":1,"out":` + long + `,"b":2}`, `{"a":1,"out":0,"b":2}`},
		{`{"out":` + long + `}`, `{"out":0}`},
		{" {\n\"out\" : " + long + " ,\t\"in\":{\"out\":" + long + "} } ", " {\n\"out\" : 0 ,\t\"in\":0 } "},
		{`{"out":"short","x":{"out":` + long + `},"y":["out",` + long + `],"z":"out"}`, ``},
		{`{"in":[1,2],"out":{"a":` + long + `},"out":` + long + `}`, `{"in":[1,2],"out":0,"out":0}`},
		{`{}`, ``}, {`[` + long + `]`, ``}, {`not json "out"`, ``}, {`{"out":` + long, ``}, {``, ``},
	} {
		skel, ps := CutFields([]byte(tc.obj), 20, "out", "in")
		if tc.want == "" {
			tc.want = tc.obj
		}
		if string(skel) != tc.want || (len(ps) == 0) != (tc.want == tc.obj) {
			t.Errorf("%s\ncut to %s (%d pieces), want %s", tc.obj, skel, len(ps), tc.want)
		}
		at, got := make([]int, len(ps)), make([][]byte, len(ps))
		for i, p := range ps {
			at[i], got[i] = p.At, p.JSON
		}
		if back, err := JoinTop(skel, at, got); err != nil || string(back) != tc.obj {
			t.Errorf("%s\njoined back as %s, %v", tc.obj, back, err)
		}
	}
}

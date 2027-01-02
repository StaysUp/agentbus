package run

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestKeepNoModelOutput(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		in        []byte
		total     int64
		wantOut   string
		wantBytes int64
		wantCut   bool
	}{
		{
			name:      "empty",
			in:        nil,
			total:     0,
			wantOut:   "",
			wantBytes: 0,
			wantCut:   false,
		},
		{
			name:      "invalid utf8 replaced without flagging truncation",
			in:        []byte("caf\xe9 42\n"),
			total:     8,
			wantOut:   "caf\uFFFD 42\n",
			wantBytes: 8,
			wantCut:   false,
		},
		{
			name:      "exact cap not truncated",
			in:        bytes.Repeat([]byte("a"), NoModelOutput),
			total:     NoModelOutput,
			wantOut:   strings.Repeat("a", NoModelOutput),
			wantBytes: NoModelOutput,
			wantCut:   false,
		},
		{
			name:      "over cap after newline keeps end and flags truncated",
			in:        append([]byte("\n"), bytes.Repeat([]byte("a"), NoModelOutput)...),
			total:     NoModelOutput + 1,
			wantOut:   strings.Repeat("a", NoModelOutput),
			wantBytes: NoModelOutput + 1,
			wantCut:   true,
		},
		{
			name:      "over cap mid word drops first word and flags truncated",
			in:        append([]byte("secretprefix "), bytes.Repeat([]byte("b"), NoModelOutput-4)...),
			total:     NoModelOutput + 9,
			wantOut:   " " + strings.Repeat("b", NoModelOutput-4),
			wantBytes: NoModelOutput + 9,
			wantCut:   true,
		},
		{
			name:      "tail buffer already dropped earlier bytes",
			in:        []byte("last line\n"),
			total:     RunOutputMax + 10,
			wantOut:   "last line\n",
			wantBytes: RunOutputMax + 10,
			wantCut:   true,
		},
		{
			name:      "split multibyte rune at cap boundary drops partial word",
			in:        append(append([]byte("x"), []byte("€")...), append([]byte(" ok\n"), bytes.Repeat([]byte("z"), NoModelOutput-6)...)...),
			total:     NoModelOutput + 2,
			wantOut:   " ok\n" + strings.Repeat("z", NoModelOutput-6),
			wantBytes: NoModelOutput + 2,
			wantCut:   true,
		},
		{
			name:      "invalid utf8 expansion at raw cap is bounded after replacement",
			in:        bytes.Repeat([]byte{0xff, 'A'}, NoModelOutput/2),
			total:     NoModelOutput,
			wantOut:   "",
			wantBytes: NoModelOutput,
			wantCut:   true,
		},
		{
			name:      "invalid utf8 expansion with newline keeps valid suffix under cap",
			in:        append(bytes.Repeat([]byte{0xff, 'A'}, NoModelOutput/2-4), []byte("\nend ok\n")...),
			total:     NoModelOutput,
			wantOut:   "\nend ok\n",
			wantBytes: NoModelOutput,
			wantCut:   true,
		},
		{
			name:      "rune boundary trim landing after newline clears stale cut flag",
			in:        append([]byte("xA\n\xff"), bytes.Repeat([]byte("A"), NoModelOutput-3)...),
			total:     NoModelOutput + 1,
			wantOut:   "\uFFFD" + strings.Repeat("A", NoModelOutput-3),
			wantBytes: NoModelOutput + 1,
			wantCut:   true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, n, cut := keepNoModelOutput(tc.in, tc.total)
			if len(out) > NoModelOutput || !utf8.ValidString(out) {
				t.Fatalf("keepNoModelOutput() produced invalid or oversized output: len=%d valid=%v", len(out), utf8.ValidString(out))
			}
			if out != tc.wantOut || n != tc.wantBytes || cut != tc.wantCut {
				t.Fatalf("keepNoModelOutput() = (%q, %d, %v), want (%q, %d, %v)",
					out, n, cut, tc.wantOut, tc.wantBytes, tc.wantCut)
			}
		})
	}
}

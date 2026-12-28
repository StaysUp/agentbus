package main

import (
	"strings"
	"testing"
)

// up's built-in runner reads its enrollment token and build from its
// standard input, marked by builtinEnv, which holds no secret. A runner
// without the mark never reads its input.
func TestReadBuiltinFromStdin(t *testing.T) {
	marked := func(k string) string {
		if k == builtinEnv {
			return builtinMark
		}
		return ""
	}
	b := readBuiltin(marked, strings.NewReader("abe_tok build1\n"))
	if b == nil || b.enroll != "abe_tok" || b.build != "build1" || !b.process {
		t.Fatalf("the built-in runner read %+v", b)
	}
	in := strings.NewReader("abe_tok build1\n")
	if b := readBuiltin(func(string) string { return "" }, in); b != nil || in.Len() == 0 {
		t.Fatalf("an unmarked runner: %+v, its input read: %v", b, in.Len() == 0)
	}
}

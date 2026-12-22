package tokenshape

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every token prefix AgentBus mints is one of prefixes: no Go file of the
// module but tokenshape.go writes one as a literal, so a new kind of token
// names a constant here, and the gateway's guard and the Sender know it.
func TestTokenPrefixesHaveOneOwner(t *testing.T) {
	// At a literal's start, so "abz_%s" and "abz_" + x are both found.
	lit := regexp.MustCompile(`"ab[a-z]_`)
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != ".." && strings.HasPrefix(d.Name(), "_") || d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || filepath.ToSlash(p) == "../tokenshape/tokenshape.go" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if m := lit.Find(b); m != nil {
			t.Errorf("%s writes the token prefix %s: name a constant of tokenshape/tokenshape.go", p, m)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Is and IsBytes agree, on each prefix and on values that are none.
func TestIsAndIsBytesAgree(t *testing.T) {
	for _, v := range append(Prefixes(), "", "ab", "abz_x", "sk-ant-api03-FAKE", "Bearer abr_x") {
		if Is(v) != IsBytes([]byte(v)) {
			t.Errorf("%q: Is %v, IsBytes %v", v, Is(v), IsBytes([]byte(v)))
		}
	}
	for _, p := range Prefixes() {
		if !Is(p + "x") {
			t.Errorf("%q is not read as a token", p+"x")
		}
	}
}

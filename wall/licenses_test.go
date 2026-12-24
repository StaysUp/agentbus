package wall

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The licence texts the repo keeps in licenses/, which tools/pack-tools.sh
// puts in the bundles instead of downloading them (#522), each have a source
// line in tools.lock and the bytes of its sha256. A changed byte fails here,
// before a release's pack does.
func TestKeptLicencesMatchTheLock(t *testing.T) {
	sums := map[string]string{}
	for _, line := range strings.Split(lockText, "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[0] == "source" {
			sums[f[1]] = f[2]
		}
	}
	entries, err := os.ReadDir("licenses")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("licenses/ holds no file")
	}
	for _, e := range entries {
		want, ok := sums[e.Name()]
		if !ok {
			t.Errorf("licenses/%s has no source line in tools.lock", e.Name())
			continue
		}
		b, err := os.ReadFile(filepath.Join("licenses", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("licenses/%s: sha256 %s, tools.lock says %s", e.Name(), got, want)
		}
	}
}

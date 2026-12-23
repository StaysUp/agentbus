package credentials

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A fake key: the shape OpenRouter's have, no one's credential.
const fakeORKey = "sk-or-v1-fake0000111122223333444455556666777788889999"

func TestKeyRefusedShapes(t *testing.T) {
	for _, bad := range []string{"", "   ", "a b", "a\tb", "a\nb", "a\x00b", "a\x7fb", strings.Repeat("k", MaxKeyLen+1)} {
		if _, err := CleanKey(bad); !errors.Is(err, ErrBadKey) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	if k, err := CleanKey("  " + fakeORKey + "\n"); err != nil || k != fakeORKey {
		t.Fatalf("trimmed: %v", err)
	}
}

// Each model key is the secret model/<name>, and no other name is one.
func TestModelKeyNames(t *testing.T) {
	for _, n := range KeyNames {
		k, err := ModelKey(n)
		if err != nil || k.String() != "model/"+n {
			t.Fatalf("%s: %v %v", n, k, err)
		}
	}
	for _, n := range []string{"", "subscription", "github", "Anthropic"} {
		if _, err := ModelKey(n); err == nil {
			t.Fatalf("%q is a model key", n)
		}
	}
}

// No migration code before 1.0 (his rule, 2026-12-17): a key kept the old
// way, <name>.key.json in the subscriptions folder, is not read by the store,
// and the store keeps nothing there. The person sets it again.
func TestOldKeyFileIsNotRead(t *testing.T) {
	home := t.TempDir()
	subs := &Subscriptions{Dir: filepath.Join(home, "subscriptions")}
	if err := os.MkdirAll(subs.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := subs.KeyFile(KeyAnthropic)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"key":"sk-ant-FAKEoldKeyFile0123456789abcdef","set_at":"2026-12-01T00:00:00Z"}`
	if err := os.WriteFile(old, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &Files{Dir: filepath.Join(home, "secrets"), Record: func(Change) error { return nil }}
	n, _ := ModelKey(KeyAnthropic)
	if st, err := f.Status(n); err != nil || st.Set || st.Unusable {
		t.Fatalf("the old file shows as a secret: %+v %v", st, err)
	}
	if list, err := f.List(); err != nil || len(list) != 0 {
		t.Fatalf("listed: %v %v", list, err)
	}
	r, _ := http.NewRequest("GET", "https://api.anthropic.com/v1/models", nil)
	var resp *http.Response
	var m *Missing
	if err := f.Use(n, Call{Req: r, Host: "api.anthropic.com", Via: newVendor(t).via, Reply: &resp}); !errors.As(err, &m) {
		t.Fatalf("used: %v", err)
	}
	if b, err := os.ReadFile(old); err != nil || string(b) != body {
		t.Fatalf("the old file changed: %v", err)
	}
}

package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// The account key is a one-way hash of the fields the entry lists, all of
// them, with the harness's name: never a value of the output, and nothing
// when a field is missing, empty or not a string.
func TestAccountKey(t *testing.T) {
	info := Info{Name: "claude", Plan: &Plan{Account: []string{"orgId", "email"}}}
	out := `{"loggedIn":true,"email":"someone@example.com","orgId":"00000000-0000-0000-0000-000000000001","orgName":"x"}`
	sum := sha256.Sum256([]byte("claude\x0000000000-0000-0000-0000-000000000001\x00someone@example.com\x00"))
	want := hex.EncodeToString(sum[:])
	got := AccountKey(info, out)
	if got != want || !AccountShape(got) {
		t.Fatalf("key %q, want %q", got, want)
	}
	if strings.Contains(got, "someone") || strings.Contains(got, "0000-0000") {
		t.Fatal("the key holds a value")
	}
	// Another email in the same organisation is another key: a team plan.
	if AccountKey(info, strings.Replace(out, "someone@", "other@", 1)) == got {
		t.Error("two people in one organisation share a key")
	}
	for _, bad := range []string{"", "not json", `{"email":"a@b.c"}`, `{"email":"a@b.c","orgId":""}`, `{"email":"a@b.c","orgId":7}`, `["x"]`} {
		if k := AccountKey(info, bad); k != "" {
			t.Errorf("%q: key %q", bad, k)
		}
	}
	if k := AccountKey(Info{Name: "codex"}, out); k != "" {
		t.Errorf("an entry with no account fields: %q", k)
	}
	for _, k := range []string{"", want} {
		if !AccountShape(k) {
			t.Errorf("%q is a key's shape", k)
		}
	}
	for _, k := range []string{"abc", strings.ToUpper(want), "someone@example.com" + want[:45]} {
		if AccountShape(k) {
			t.Errorf("%q is not a key's shape", k)
		}
	}
}

// Every registry entry's plan data names its windows and quota by exact
// names, and the account fields only of an entry with a status command.
func TestPlanDataInTheRegistry(t *testing.T) {
	for _, h := range All() {
		info := h.Info()
		p := info.Plan
		if p == nil {
			continue
		}
		if len(p.Account) > 0 && len(info.StatusArgs) == 0 {
			t.Errorf("%s: account fields with no status command", info.Name)
		}
		for _, w := range p.Windows {
			if w.Name == "" || w.Used == "" || w.Scale <= 0 || (w.Minutes == 0) == (w.MinutesHeader == "") {
				t.Errorf("%s: window %+v", info.Name, w)
			}
		}
		if q := p.Quota; q != nil && (!strings.HasPrefix(q.Path, "/") || q.Format != QuotaBuckets) {
			t.Errorf("%s: quota %+v", info.Name, q)
		}
	}
	if PlanOf("claude") == nil || PlanOf("codex") == nil || PlanOf("agy") == nil || PlanOf("opencode") != nil || PlanOf("nosuch") != nil {
		t.Error("plan data per entry")
	}
}

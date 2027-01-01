package needs

import (
	"strings"
	"testing"
)

// SemVer 2.0.0, section 11: its own two examples of the order, and what a tool
// really prints.
func TestVersionsAreInOrder(t *testing.T) {
	t.Parallel()
	for _, order := range [][]string{
		{"1.0.0", "2.0.0", "2.1.0", "2.1.1"},
		{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0"},
		{"0.0.0-beta-1", "0.0.0", "0.9", "0.164.0", "2.1.99", "2.1.318", "2.1.358-rc.1", "2.1.358", "2.2", "10.0.0", "2026.12.29", "99999999999999999999.0.0"},
	} {
		for i, a := range order {
			for j, b := range order {
				va, okA := parseVersion(a)
				vb, okB := parseVersion(b)
				if !okA || !okB {
					t.Fatalf("%s or %s is not read", a, b)
				}
				if c := va.compare(vb); (c < 0) != (i < j) || (c == 0) != (i == j) {
					t.Errorf("%s against %s: %d", a, b, c)
				}
			}
		}
	}
	for _, same := range [][2]string{{"2.1", "2.1.0"}, {"2", "2.0.0"}, {"v1.2.3", "1.2.3"}, {"1.2.3+linux.1", "1.2.3+mac"}, {"2026.01.05", "2026.1.5"}} {
		a, _ := parseVersion(same[0])
		b, _ := parseVersion(same[1])
		if a.compare(b) != 0 {
			t.Errorf("%s and %s differ", same[0], same[1])
		}
	}
	for _, no := range []string{"", "latest", "1.2.3.4", "1..2", "1.2.3-", "1.2.3-a..b", "stable-2", " 1.2"} {
		if _, ok := parseVersion(no); ok {
			t.Errorf("%q is read as a version", no)
		}
	}
}

func TestRange(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		v, r string
		in   bool
	}{
		{"2.1.353", ">=2.1.300 <3", true},
		{"2.1.300", ">=2.1.300 <3", true},
		{"2.1", ">=2.1.300 <3", false},
		{"3.0.0", ">=2.1.300 <3", false},
		{"3.0.0-rc.1", ">=2.1.300 <3", true}, // a pre-release compares like any version
		{"0.0.0-beta-1", ">=2.1.300 <3", false},
		{"latest", ">=0", false},
		{"", ">=0", false},
		{"2.1.300", ">2.1.300", false},
		{"2.1.301", ">2.1.300", true},
		{"2.1.300", "<=2.1.300", true},
		{"2.1.300", "=2.1.300", true},
		{"2.1.300+build", "=2.1.300", true},
		{"2.1.301", "=2.1.300", false},
		{"2.1.300", "nonsense", false},
	} {
		if got := InRange(c.v, c.r); got != c.in {
			t.Errorf("%q in %q: %v", c.v, c.r, got)
		}
	}
	for _, ok := range []string{">=1", ">=2.1.300 <3", "=1.2.3-rc.1", ">1  <=2"} {
		if !RangeOK(ok) {
			t.Errorf("%q is refused", ok)
		}
	}
	for _, no := range []string{"", " ", "2.1.300", ">= 2.1", "^2", "~2.1", "2.x", ">=2 || <1", "==2", "=>2", ">=latest", ">=1" + strings.Repeat(" ", MaxRange)} {
		if RangeOK(no) {
			t.Errorf("%q is taken as a range", no)
		}
	}
}

// Any version known meets a need, the runner's finding or a label's. Neither
// overrules the other.
func TestUnmet(t *testing.T) {
	t.Parallel()
	unread := func(name string) bool { return name == "claude" }
	linux, claude, claude3, browser := RunnerNeed{OS: "linux"}, RunnerNeed{Name: "claude"}, RunnerNeed{Name: "claude", Version: ">=3"}, RunnerNeed{Name: "browseros", Version: ">=1"}
	found := func(v string, labels ...string) Machine {
		return Machine{OS: "linux", Found: map[string]string{"claude": v}, Labels: labels}
	}
	for name, c := range map[string]struct {
		n                RunnerNeed
		m                Machine
		missing, unknown string
	}{
		"its system":                        {linux, Machine{OS: "linux"}, "", ""},
		"another system":                    {linux, Machine{OS: "darwin"}, "Linux", ""},
		"a label is no system":              {linux, Machine{OS: "darwin", Labels: []string{"linux"}}, "Linux", ""},
		"a system not known":                {linux, Machine{}, "", "Linux"},
		"found":                             {claude, found(""), "", ""},
		"a label with no version":           {claude, Machine{Labels: []string{"claude"}}, "", ""},
		"a label with one":                  {claude, Machine{Labels: []string{"claude@latest"}}, "", ""},
		"not there":                         {claude, Machine{}, "claude", ""},
		"not known":                         {claude, Machine{Unread: unread}, "", "claude"},
		"found in range":                    {claude3, found("3.1"), "", ""},
		"found out of range":                {claude3, found("2.9"), "claude >=3", ""},
		"found with no version":             {claude3, found(""), "claude >=3", ""},
		"updated past an old label":         {claude3, found("3.1", "claude@2.9"), "", ""},
		"a label past an old finding":       {claude3, found("2.9", "claude@3.1"), "", ""},
		"one of two labels":                 {claude3, Machine{Labels: []string{"claude@2", "claude@3"}}, "", ""},
		"both out of range":                 {claude3, found("2.9", "claude@2"), "claude >=3", ""},
		"a label's version is none":         {claude3, Machine{Labels: []string{"claude@latest"}}, "claude >=3", ""},
		"a label while not known":           {claude3, Machine{Labels: []string{"claude@3"}, Unread: unread}, "", ""},
		"an old label while not known":      {claude3, Machine{Labels: []string{"claude@2"}, Unread: unread}, "", "claude >=3"},
		"what no runner looks for":          {browser, Machine{Unread: unread}, "browseros >=1", ""},
		"another name that starts the same": {claude, Machine{Labels: []string{"claude-x@3", "claudex"}}, "claude", ""},
	} {
		missing, unknown := Unmet([]RunnerNeed{c.n}, c.m)
		if What(missing) != c.missing || What(unknown) != c.unknown {
			t.Errorf("%s: missing %q, unknown %q, want %q and %q", name, What(missing), What(unknown), c.missing, c.unknown)
		}
	}
	missing, _ := Unmet([]RunnerNeed{linux, claude3, browser}, Machine{OS: "darwin"})
	if got := What(missing); got != "Linux, claude >=3 and browseros >=1" {
		t.Errorf("three missing: %q", got)
	}
}

// A need's texts on one system take the place of its own, each by itself.
func TestTextsOfAPlatform(t *testing.T) {
	t.Parallel()
	n := RunnerNeed{Name: "claude", How: "how", Short: "short", URL: "url", Platforms: map[string]Platform{"darwin": {How: "mac how"}}}
	if m := n.On("darwin"); m.How != "mac how" || m.Short != "short" || m.URL != "url" {
		t.Errorf("on darwin: %+v", m)
	}
	if m := n.On("linux"); m.How != "how" {
		t.Errorf("on linux: %+v", m)
	}
}

// A need's name is a label's, so each label may be needed: always-on too. The
// rest of its check is the packages' (packages/needs_test.go).
func TestANeedsNameIsALabelsName(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"always-on", "browseros", "gpu.a100", "Office:2", "claude"} {
		if _, r := Parse([]any{map[string]any{"name": ok, "how": "h"}}, "needs"); r != nil {
			t.Errorf("%s: %v", ok, r)
		}
	}
	for _, no := range []string{"", "-on", "always on", "a@1", strings.Repeat("a", 65)} {
		if _, r := Parse([]any{map[string]any{"name": no, "how": "h"}}, "needs"); r == nil || r.Field != "needs[0].name" {
			t.Errorf("%q: %v", no, r)
		}
	}
}

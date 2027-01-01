package needs

// Versions and ranges, by SemVer 2.0.0's order of precedence (section 11).
// Our own few lines: golang.org/x/mod/semver wants a leading v and has no
// ranges, and a range library brings npm's whole syntax, which no package needs.

import (
	"regexp"
	"strings"
)

// versionShape is what a version may look like: what a runner's probe reads
// (harness.VersionToken) and what a label may say after its @.
var versionShape = regexp.MustCompile(`^v?([0-9]+)(?:\.([0-9]+))?(?:\.([0-9]+))?(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z.-]+)?$`)

var digits = regexp.MustCompile(`^[0-9]+$`)

// version is one version: its three numbers as digits, so none is too large,
// and its pre-release. Build data is not kept: it has no precedence.
type version struct {
	nums [3]string
	pre  []string
}

// parseVersion reads s. A missing minor or patch is 0. ok is false for what is
// no version, such as latest.
func parseVersion(s string) (v version, ok bool) {
	m := versionShape.FindStringSubmatch(s)
	if m == nil {
		return v, false
	}
	copy(v.nums[:], m[1:4])
	if m[4] != "" {
		v.pre = strings.Split(m[4], ".")
	}
	return v, true
}

// compareNumbers compares two numbers of any length, written in digits.
func compareNumbers(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}

// compare is less than 0, 0 or more as v comes before, with or after w.
func (v version) compare(w version) int {
	for i := range v.nums {
		if c := compareNumbers(v.nums[i], w.nums[i]); c != 0 {
			return c
		}
	}
	// A pre-release comes before its release.
	if len(v.pre) == 0 || len(w.pre) == 0 {
		return len(w.pre) - len(v.pre)
	}
	for i := range min(len(v.pre), len(w.pre)) {
		a, b := v.pre[i], w.pre[i]
		aNum, bNum := digits.MatchString(a), digits.MatchString(b)
		c := 0
		switch {
		case aNum && bNum:
			c = compareNumbers(a, b)
		case aNum: // a number comes before a word
			c = -1
		case bNum:
			c = 1
		default:
			c = strings.Compare(a, b)
		}
		if c != 0 {
			return c
		}
	}
	return len(v.pre) - len(w.pre)
}

// MaxRange bounds a range, in bytes.
const MaxRange = 64

// comparator is one condition of a range.
type comparator struct {
	op string
	v  version
}

// parseRange reads s: comparators joined by spaces, all of which must hold.
func parseRange(s string) (out []comparator, ok bool) {
	if len(s) > MaxRange {
		return nil, false
	}
	for _, f := range strings.Fields(s) {
		n := len(f) - len(strings.TrimLeft(f, "<>="))
		c := comparator{op: f[:n]}
		switch c.op {
		case ">=", ">", "<=", "<", "=":
		default:
			return nil, false
		}
		if c.v, ok = parseVersion(f[n:]); !ok {
			return nil, false
		}
		out = append(out, c)
	}
	return out, len(out) > 0
}

// BadRange is why a version range is refused.
const BadRange = "must be a version range of at most 64 bytes, as text: one or more of >=, >, <=, < and =, each with a version right after it, joined by spaces, such as \">=2.1.300 <3\"; all of them must hold"

// RangeOK says s is a range a need may carry.
func RangeOK(s string) bool {
	_, ok := parseRange(s)
	return ok
}

// InRange says the version v is in the range r. What is no version is in none.
func InRange(v, r string) bool {
	have, ok := parseVersion(v)
	conds, good := parseRange(r)
	if !ok || !good {
		return false
	}
	for _, c := range conds {
		n := have.compare(c.v)
		holds := map[string]bool{">=": n >= 0, ">": n > 0, "<=": n <= 0, "<": n < 0, "=": n == 0}[c.op]
		if !holds {
			return false
		}
	}
	return true
}

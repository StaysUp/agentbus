package harness

// Plan usage, as data per registry entry: which reply headers say how much of
// the person's plan is used, which service call's reply body says it, and
// which fields of the status command's output name the account. The gateway
// reads only what the entry of the call's harness lists (gateway/plan.go);
// the probe reads only the account fields, and keeps a one-way hash of them
// (Probe). Core names no vendor.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// Plan is how a harness's vendor says plan usage, and how its status command
// names the account.
type Plan struct {
	// Windows are the reply headers of each window, read on every model
	// reply of a call of this harness. A header not listed is never read.
	Windows []PlanWindow
	// ZeroWithoutWindowIsAbsent means zero usage with neither a duration
	// nor a reset time signals that the window is absent.
	ZeroWithoutWindowIsAbsent bool
	// Quota, when set, is a service call whose reply body says the usage.
	Quota *PlanQuota
	// Vendor is the vendor the gateway records the harness's model calls
	// under (its adapter's Vendor). A reading its status command printed
	// (Info.ReadStatus) is recorded under it too, so one window is one row
	// whichever way it was read. Empty: the status command prints no usage.
	Vendor string
	// Account are the top-level fields of StatusArgs' JSON output that
	// together name the account, each a non-empty string. The probe hashes
	// them (AccountKey) and drops the output. Empty: the status command
	// names no account we may read, and readings are keyed by machine.
	Account []string
}

// PlanWindow is one window's reply headers, each a name as it is, never a
// prefix: the percent used, and when it resets. Scale turns the used value
// into a percent; Minutes is the window's length when the vendor fixes it by
// name, else MinutesHeader says it.
type PlanWindow struct {
	Name                string
	Used, Reset, Status string
	MinutesHeader       string
	Minutes             int
	Scale               float64
}

// PlanQuota is a service call whose 200 reply body holds the usage, in
// Format.
type PlanQuota struct {
	// Path is the vendor path of the call, as the adapter names it.
	Path string
	// Format names the body's layout, one the gateway reads.
	Format string
}

// Quota formats the gateway reads.
const (
	// QuotaBuckets is Code Assist's retrieveUserQuotaSummary body: groups of
	// buckets, each with an id, the fraction left and a reset time.
	QuotaBuckets = "buckets"
)

// PlanOf is the plan data of the harness named name, or nil.
func PlanOf(name string) *Plan {
	h, ok := Get(name)
	if !ok {
		return nil
	}
	return h.Info().Plan
}

// AccountKey is the one-way key of the account the JSON status output out
// names, by info's Plan.Account fields: the SHA-256, in hex, of the
// harness's name and each field's value, each ended by a zero byte. Empty
// when the entry lists no field, or out lacks one. No value of out is kept.
func AccountKey(info Info, out string) string {
	if info.Plan == nil || len(info.Plan.Account) == 0 {
		return ""
	}
	var fields map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &fields) != nil {
		return ""
	}
	h := sha256.New()
	h.Write([]byte(info.Name))
	h.Write([]byte{0})
	for _, name := range info.Plan.Account {
		v, ok := fields[name].(string)
		if !ok || v == "" || strings.IndexByte(v, 0) >= 0 {
			return ""
		}
		h.Write([]byte(v))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// AccountShape says key is "" or an account key's shape: 64 lower-case hex
// digits (AccountKey).
func AccountShape(key string) bool {
	if key == "" {
		return true
	}
	if len(key) != 64 {
		return false
	}
	for _, c := range key {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

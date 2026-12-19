// Package settings is where the person's settings live: the policy, the
// instructions every turn gets, and the list of the data folder's own files,
// which no turn may edit. The rest of the code reads and writes them through
// Store only.
//
// DB is control's store: settings.db in the data folder, reached only
// through the API, with the defaults in code under a version (defaults.go).
// Remote is a runner's: the server's settings, read through the runner
// protocol with the runner's token, so every runner follows the one policy.
// Files keeps the settings as files (permissions.toml, instructions.md) in
// one folder. No service uses it: tests do, as a store that needs no
// database.
//
// The package imports nothing of the module, so every package may use it.
package settings

import (
	"errors"
	"path/filepath"
	"strings"
	"time"
)

// Store keeps the settings. Each read is fresh: a store never hands back a
// copy older than the call.
type Store interface {
	// Policy is the policy as written, every value filled (Policy). Its
	// folders are as written: Policy.Resolve makes them paths on the
	// machine that runs the turn. A policy that cannot be used is an
	// *Error.
	Policy() (Policy, Version, error)
	// SetPolicy writes p when the stored policy is still at match, or
	// whatever it is with Any. It returns what it stored. A value out of
	// range is an *Invalid; a store moved past match is ErrChanged.
	SetPolicy(p Policy, match Version) (Policy, Version, error)
	// Instructions is the text every turn gets, before {session} is filled
	// in. Text that cannot be used is an *Error.
	Instructions() (string, Version, error)
	// SetInstructions writes text as SetPolicy writes a policy.
	SetInstructions(text string, match Version) (Version, error)
	// Protected are files no turn may edit with its edit tools: the data
	// folder's settings, saved agents, tokens and stores.
	Protected() []string
}

// policyChanger is a store that changes some keys of the policy itself
// (DB.ChangePolicy).
type policyChanger interface {
	ChangePolicy(change Policy, match Version) (Policy, Version, error)
}

// ChangePolicy writes the keys change sets, each key it leaves out keeping
// what s holds, when the policy is still at match: s's own ChangePolicy when
// it has one, else its policy with change on top, written whole. change is
// read with the keys it leaves out unset (DecodePolicyChange).
func ChangePolicy(s Store, change Policy, match Version) (Policy, Version, error) {
	if c, ok := s.(policyChanger); ok {
		return c.ChangePolicy(change, match)
	}
	if err := change.Check(); err != nil {
		return Policy{}, "", &Invalid{Why: err.Error()}
	}
	cur, v, err := s.Policy()
	if err != nil {
		return Policy{}, "", err
	}
	if match != Any && match != v {
		return Policy{}, "", ErrChanged
	}
	p, err := change.over(cur)
	if err != nil {
		return Policy{}, "", &Invalid{Why: err.Error()}
	}
	return s.SetPolicy(p, v)
}

// Snapshot is the settings a turn starts under, read at one moment: the
// policy, the instructions, and the settings version (Revision), which the
// turn records on its turn.started.
type Snapshot struct {
	Policy              Policy
	PolicyVersion       Version
	Instructions        string
	InstructionsVersion Version
	// Revision is the settings version: it moves up by one with every
	// change of the settings. 0 for a store that keeps none, such as files.
	Revision int64
	// HistoryBudget is the history budget own replay keeps the turn's
	// history within, a share of the model's window, read at the same
	// moment: the policy's context.history_budget, or what a runner's
	// server sent on its own (RunnerSettings.Budget). The turn records it
	// on its turn.started, and own replay fits by that record.
	HistoryBudget float64
}

// snapshotter is a store that reads every setting at one moment.
type snapshotter interface {
	Snapshot() (Snapshot, error)
}

// Read is s's settings at one moment: its own Snapshot when it has one,
// else its policy and instructions read one after the other, at version 0.
func Read(s Store) (Snapshot, error) {
	if sn, ok := s.(snapshotter); ok {
		return sn.Snapshot()
	}
	var out Snapshot
	var err error
	if out.Policy, out.PolicyVersion, err = s.Policy(); err != nil {
		return Snapshot{}, err
	}
	if out.Instructions, out.InstructionsVersion, err = s.Instructions(); err != nil {
		return Snapshot{}, err
	}
	out.HistoryBudget = out.Policy.HistoryBudget()
	return out, nil
}

// ruleKeeper is a store that keeps the rules each turn took (DB.KeepRules).
type ruleKeeper interface {
	KeepRules(p Policy, v Version) error
	Rules(v Version) (Policy, bool, error)
}

// Keep keeps p, the policy a turn takes at its start, under its version v, so
// everything the turn does later is decided by the same rules (RulesOf). A
// store that keeps no history keeps nothing: its turns can be held only to the
// rules while the policy is still at v.
func Keep(s Store, p Policy, v Version) error {
	if k, ok := s.(ruleKeeper); ok {
		return k.KeepRules(p, v)
	}
	return nil
}

// RulesOf is the policy a turn took at its start under version v: as s kept
// it (Keep), or s's policy while it is still at v. found is false when s has
// neither: the turn's rules are not known, and nothing may be decided by
// other rules in their place.
func RulesOf(s Store, v Version) (p Policy, found bool, err error) {
	if k, ok := s.(ruleKeeper); ok {
		if p, found, err = k.Rules(v); err != nil || found {
			return p, found, err
		}
	}
	p, cur, err := s.Policy()
	if err != nil || cur != v {
		return Policy{}, false, err
	}
	return p, true, nil
}

// FromRunner is the snapshot rs carries, checked as a runner checks what the
// server sent it: a policy or instructions it refuses are an *Error.
func FromRunner(rs RunnerSettings) (Snapshot, error) {
	p := rs.Permissions
	p.fill() // first: a retired value an older server sends reads as the one that holds now
	if err := p.Check(); err != nil {
		return Snapshot{}, &Error{Setting: "permissions", Where: remoteWhere, Why: "the server sent a policy this runner refuses: " + err.Error(), Fix: remoteFix}
	}
	p.where, p.fix = folderWhere, folderFix
	if err := CheckInstructions([]byte(rs.Instructions)); err != nil {
		return Snapshot{}, &Error{Setting: "instructions", Where: remoteWhere, Why: "the server sent instructions this runner refuses: " + err.Error(), Fix: remoteFix}
	}
	// The budget the server sent on its own first: a server from 0.6.7 to
	// 0.6.10 sends it there only, and its policy reads as the default.
	budget := rs.Budget
	if budget <= 0 || budget > 1 {
		budget = p.HistoryBudget()
	}
	return Snapshot{Policy: p, PolicyVersion: rs.PermissionsVersion, Instructions: rs.Instructions,
		InstructionsVersion: rs.InstructionsVersion, Revision: rs.SettingsVersion, HistoryBudget: budget}, nil
}

// Version names one state of a setting, for an ETag. It changes whenever the
// setting does, by the API or by hand.
type Version string

// Any matches every version: If-Match: *.
const Any Version = "*"

// ErrChanged: the setting is no longer at the version the writer read. It
// was changed in between, through the API or by hand.
var ErrChanged = errors.New("settings: changed since read")

// ErrReadOnly: this store's settings are kept elsewhere, such as a runner's,
// which are the server's.
var ErrReadOnly = errors.New("settings: read-only here")

// Error is a setting that cannot be used. A turn's refusal reads
// "<Where> cannot be used, so the turn did not start: <Why>. <Fix>, and send
// the turn again." Version, when set, is the version of what is there, so a
// writer can replace it.
type Error struct {
	Setting string // "permissions" or "instructions"
	Where   string // such as "the permissions file permissions.toml in the data folder"
	Why     string // what is wrong, in words of its own
	Fix     string // such as "Fix the file, or remove it for the defaults"
	Version Version
}

func (e *Error) Error() string { return e.Where + " cannot be used: " + e.Why }

// Invalid is a value a writer sent that is out of range. Why names the key.
type Invalid struct{ Why string }

func (e *Invalid) Error() string { return e.Why }

// The data folder's files.
const (
	PolicyFile       = "permissions.toml"
	InstructionsFile = "instructions.md"
	AgentsFile       = "agents.json"
	// ToolsFile is the tool registry's overlay (package toolreg): the tools
	// the person added and the built-ins they removed. A turn that could edit
	// it would change the tools served, so it is a protected file.
	ToolsFile = "tools.json"
)

// dataFiles are control's data folder's own files, which no turn may edit: a
// turn that could would raise its own limits, or read a token, or point
// agentbus open at a listener of its own (address).
var dataFiles = []string{PolicyFile, InstructionsFile, AgentsFile, ToolsFile, "token", "turn_keys", "ab.sock", "turns_token",
	"enroll_token", "events.db", "jobs.db", DBFile, KeptRulesFile, "address"}

// runnerFiles are a runner's own files in its state folder, which no turn
// may edit: a turn that edited them could rewrite a turn's record, take the
// runner's identity, change its folders or retire up's built-in runner
// (build).
var runnerFiles = []string{"runner.json", "events.db", "folders.json", "build"}

// DataFiles are control's own files in its data folder dir: a runner that
// hides that folder from its turns (up's built-in one) protects them too.
func DataFiles(dir string) []string { return protectedOf(dir, dataFiles) }

// protected is dataFiles under dir.
func protected(dir string) []string { return protectedOf(dir, dataFiles) }

// protectedOf is each of files under dir.
func protectedOf(dir string, files []string) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, filepath.Join(dir, f))
	}
	return out
}

// CopySuffix ends the name of a copy of the data folder that the settings
// upgrade of a release before 0.7.1 made (cmd/agentbus moveCopiesIn).
const CopySuffix = "before-settings-db"

// IsCopy says name is such a copy of a data folder named base, whole or
// .partial: its name, the date and CopySuffix, such as
// .agentbus-2026-11-12-before-settings-db. It holds the data folder's token,
// so the start moves one found beside the folder into it.
func IsCopy(base, name string) bool {
	name = strings.TrimSuffix(name, ".partial")
	date, ok := strings.CutPrefix(name, base+"-")
	if !ok {
		return false
	}
	date, ok = strings.CutSuffix(date, "-"+CopySuffix)
	if !ok {
		return false
	}
	_, err := time.Parse("2006-01-02", date)
	return err == nil
}

// Package needs is what a package needs of a runner's machine, and the one rule
// that says whether a machine has it (Unmet). The queue's take, the refusal of
// a turn, why a turn waits and what the API shows all ask that rule
// (queue/needs.go). It uses nothing of the module, so the record's types
// (package event), the packages and the queue may all use it.
package needs

import (
	"slices"
	"strings"
)

// RunnerNeed is one thing a runner's machine must have: a thing by its name, or
// an operating system.
type RunnerNeed struct {
	Name      string              `json:"name,omitempty" doc:"What it is: a harness, as a runner reports it, such as codex, or another name, such as browseros or always-on, a label's name, which a machine has once a label on it says so (PUT /api/v0/runners/{id}/labels/{label}). Absent on a need for an operating system."`
	Version   string              `json:"version,omitempty" doc:"The versions of name that will do: one or more of >=, >, <=, < and =, each with a version, joined by spaces, such as >=2.1.300 <3; all of them must hold, in SemVer's order. A machine has it when the version its runner found, or the version of any label of that name on it (name@version), is in the range. Absent: any version, or none known."`
	OS        string              `json:"os,omitempty" doc:"An operating system the machine must run, as Go names it: linux, darwin (macOS) or windows. Its runner reports it; no label says it. Absent on a need for a thing by name."`
	How       string              `json:"how" doc:"How a person gets it. Plain text, at most 1024 bytes."`
	Short     string              `json:"short,omitempty" doc:"What the person does, in a few words, such as Install Codex: a screen shows it in place of how. Plain text, at most 80 characters. Absent: the package has none."`
	URL       string              `json:"url,omitempty" doc:"The page where the person does it, https, in plain ASCII, at most 512 bytes, with no name or password in it. Absent: the package names none."`
	Platforms map[string]Platform `json:"platforms,omitempty" doc:"What a person does on one operating system, by its name as Go gives it (linux, darwin, windows), where it is not the same as on the others. What an entry leaves out is as above. Absent: the same everywhere."`
}

// Platform is a need's texts on one operating system.
type Platform struct {
	How   string `json:"how,omitempty" doc:"How a person gets it there. Plain text, at most 1024 bytes."`
	Short string `json:"short,omitempty" doc:"What the person does there, in a few words. Plain text, at most 80 characters."`
	URL   string `json:"url,omitempty" doc:"The page where the person does it, https, in plain ASCII, at most 512 bytes."`
}

// osWords are the operating systems a need may name, as a person reads them.
var osWords = map[string]string{"linux": "Linux", "darwin": "macOS", "windows": "Windows"}

// OSOK says a need may name the operating system goos.
func OSOK(goos string) bool { return osWords[goos] != "" }

// OSWord is goos as a person reads it.
func OSWord(goos string) string {
	if w := osWords[goos]; w != "" {
		return w
	}
	return goos
}

// On is n with its texts as they are on goos.
func (n RunnerNeed) On(goos string) RunnerNeed {
	p := n.Platforms[goos]
	if p.How != "" {
		n.How = p.How
	}
	if p.Short != "" {
		n.Short = p.Short
	}
	if p.URL != "" {
		n.URL = p.URL
	}
	return n
}

// What is n as a sentence names it: Linux, codex or claude >=2.1.300 <3.
func (n RunnerNeed) What() string {
	switch {
	case n.OS != "":
		return OSWord(n.OS)
	case n.Version != "":
		return n.Name + " " + n.Version
	}
	return n.Name
}

// What names every one of list: Linux, agy >=1.6.1 and browseros.
func What(list []RunnerNeed) string {
	var words []string
	for _, n := range list {
		words = append(words, n.What())
	}
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// Machine is what control knows of one machine.
type Machine struct {
	// OS is its operating system, as Go names it; "" before its first report.
	OS string
	// Found are the programs its runner found, by name, each with its version,
	// "" for one that gave none.
	Found map[string]string
	// Unread says name is a program its runner looks for, and that what it found
	// is not known now. nil: everything is known.
	Unread func(name string) bool
	// Labels are every label on it: a name, or name@version.
	Labels []string
}

// Versions are the versions known of name on m: its runner's finding first,
// then each label's. has says name is there, with a version known or not.
func (m Machine) Versions(name string) (list []string, has bool) {
	add := func(v string) {
		has = true
		if v != "" && !slices.Contains(list, v) {
			list = append(list, v)
		}
	}
	if v, ok := m.Found[name]; ok {
		add(v)
	}
	for _, l := range m.Labels {
		if thing, v, _ := strings.Cut(l, "@"); thing == name {
			add(v)
		}
	}
	return list, has
}

// has says m meets n. Any version known will do, the runner's finding or a
// label's: a tool that updated itself is not held to an old label, and a label
// is not overruled by a finding.
func (m Machine) has(n RunnerNeed) bool {
	if n.OS != "" {
		return m.OS == n.OS
	}
	versions, there := m.Versions(n.Name)
	if n.Version == "" {
		return there
	}
	return slices.ContainsFunc(versions, func(v string) bool { return InRange(v, n.Version) })
}

// Unmet is the one rule: what of list m does not have (missing), and what it
// may have, which its runner has not said yet (unknown). m meets list when both
// are empty.
func Unmet(list []RunnerNeed, m Machine) (missing, unknown []RunnerNeed) {
	for _, n := range list {
		switch {
		case m.has(n):
		case n.OS != "" && m.OS == "", n.OS == "" && m.Unread != nil && m.Unread(n.Name):
			unknown = append(unknown, n)
		default:
			missing = append(missing, n)
		}
	}
	return missing, unknown
}

// Join is the one list a turn is placed by, of its agent's package's needs
// (from) and the agent's own (own): all of from, then each of own that from
// does not list as it is. Unmet reads it as any other list, so both are held
// to the one rule. Either may be empty.
func Join(from, own []RunnerNeed) []RunnerNeed {
	if len(own) == 0 {
		return from
	}
	out := slices.Clip(from)
	for _, n := range own {
		if !slices.ContainsFunc(from, n.Same) {
			out = append(out, n)
		}
	}
	return out
}

// Same says n and o ask for the same thing of a machine, whatever their texts.
func (n RunnerNeed) Same(o RunnerNeed) bool {
	return n.Name == o.Name && n.OS == o.OS && n.Version == o.Version
}

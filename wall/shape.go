package wall

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
)

// ErrPattern is why a wall is not started: a path in its settings holds a
// character srt reads as a pattern. Fixed wording, naming no path.
var ErrPattern = errors.New("wall: a folder's path holds a character srt reads as a pattern (* ? [ ]), so the wall was not started")

// The values the Copy wall's settings hold besides their two lists of paths,
// as json.Marshal writes them. Spec.Settings builds them; exact reads them
// back by its own copy here, so a change to one without the other refuses.
const (
	shapeDeniedDomains = `[]`
	shapeMachLookup    = `["com.apple.trustd.agent","com.apple.FSEvents"]`
	shapeTrue          = `true`
)

// exact is the one rule on what settings a wall may hand srt (found in
// review 2026-11-28: a check that read the settings its own way missed what
// srt reads in them). It accepts only the exact shape Spec.Settings makes,
// and answers its four lists of paths, the allowed writes, the writes
// refused inside them, the hidden reads and the reads opened again inside
// them, and which of its two shapes this
// is: sockets, every Unix socket open (allowAllUnixSockets true), or that key
// left out (Spec.NoSockets). No other difference between the two is
// accepted, and no third shape:
//
//   - Every object holds exactly the keys the builder writes, spelled the
//     same: a key srt knows and the builder does not write (srt 0.0.83's
//     filesystem.disabled, which drops every filesystem rule; its
//     allowGitConfig, credentials, ignoreViolations, the weaker-sandbox
//     switches and the rest of its schema) refuses, and so does one srt
//     does not know.
//   - Every value but the four lists is the builder's own.
//   - Every path in the lists is a plain name, as srt reads one: a string
//     (never srt's {path, literal} entry), absolute, with no "~", no
//     trailing "/", no "//", "/./" or "..", all of which srt rewrites
//     (normalizePathForSandbox), and none of "*", "?", "[" or "]", which
//     make srt read the entry as a pattern (containsGlobChars): a pattern
//     for a path that is not there is dropped on Linux, and "[abc]" is a
//     character class on macOS, so neither covers the folder of that name.
//     Such a path is refused, never escaped (ErrPattern).
//   - One exception, in allowWrite only and only where srt reads a
//     pattern there (writePatterns, macOS): an entry whose last part holds
//     "*" and no other pattern character, and is not "*" alone, below a
//     plain folder (rootedPaths, Codex's state_*.sqlite*).
//   - On Linux (linuxTools), and only there, srt's own programs are named
//     by plain paths: bwrapPath, socatPath and ripgrep, {"command": path}
//     alone. srt looks up on PATH whichever is not named, in the copy
//     (Tools). Check refuses one inside a copy or a folder of AgentBus's.
func exact(settings []byte) (allowWrite, denyWrite, denyRead, allowRead []string, sockets bool, tools []string, err error) {
	fail := func(err error) ([]string, []string, []string, []string, bool, []string, error) {
		return nil, nil, nil, nil, false, nil, err
	}
	keys := []string{"network", "filesystem", "allowPty"}
	if linuxTools {
		keys = append(keys, "bwrapPath", "socatPath", "ripgrep")
	}
	top, ok := object(settings, keys...)
	if !ok || !is(top["allowPty"], shapeTrue) {
		return fail(ErrUnprotected)
	}
	if linuxTools {
		rg, ok := object(top["ripgrep"], "command")
		if !ok {
			return fail(ErrUnprotected)
		}
		for _, raw := range []json.RawMessage{top["bwrapPath"], top["socatPath"], rg["command"]} {
			var p string
			if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &p) != nil {
				return fail(ErrUnprotected)
			}
			if err := plain(p); err != nil {
				return fail(err)
			}
			tools = append(tools, p)
		}
	}
	net, ok := object(top["network"], "deniedDomains", "allowAllUnixSockets", "allowLocalBinding", "allowMachLookup")
	if ok {
		sockets, ok = true, is(net["allowAllUnixSockets"], shapeTrue)
	} else {
		net, ok = object(top["network"], "deniedDomains", "allowLocalBinding", "allowMachLookup")
	}
	if !ok || !is(net["deniedDomains"], shapeDeniedDomains) ||
		!is(net["allowLocalBinding"], shapeTrue) || !is(net["allowMachLookup"], shapeMachLookup) {
		return fail(ErrUnprotected)
	}
	fs, ok := object(top["filesystem"], "denyRead", "allowRead", "allowWrite", "denyWrite")
	if !ok {
		return fail(ErrUnprotected)
	}
	if allowWrite, err = paths(fs["allowWrite"], writePatterns); err != nil {
		return fail(err)
	}
	if len(allowWrite) == 0 {
		return fail(ErrUnprotected)
	}
	if denyWrite, err = paths(fs["denyWrite"], false); err != nil {
		return fail(err)
	}
	if denyRead, err = paths(fs["denyRead"], false); err != nil {
		return fail(err)
	}
	if allowRead, err = paths(fs["allowRead"], false); err != nil {
		return fail(err)
	}
	return allowWrite, denyWrite, denyRead, allowRead, sockets, tools, nil
}

// object reads raw as a JSON object holding exactly these keys, each once
// as json.Unmarshal reads it, spelled the same.
func object(raw []byte, keys ...string) (map[string]json.RawMessage, bool) {
	var m map[string]json.RawMessage
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &m) != nil || len(m) != len(keys) {
		return nil, false
	}
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			return nil, false
		}
	}
	return m, true
}

// is says raw is this value, byte for byte, as json.Marshal writes it.
func is(raw json.RawMessage, want string) bool {
	return bytes.Equal(raw, []byte(want))
}

// paths reads raw as a list of plain paths, or with patterns, of a pattern
// entry's one shape too (exact).
func paths(raw json.RawMessage, patterns bool) ([]string, error) {
	var list []string
	if len(raw) == 0 || raw[0] != '[' || json.Unmarshal(raw, &list) != nil {
		return nil, ErrUnprotected
	}
	for _, p := range list {
		err := plain(p)
		if err == ErrPattern && patterns {
			err = pattern(p)
		}
		if err != nil {
			return nil, err
		}
	}
	return list, nil
}

// plain says p is a path srt reads as the name it is (exact).
func plain(p string) error {
	if strings.ContainsAny(p, "*?[]") {
		return ErrPattern
	}
	if !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return ErrUnprotected
	}
	return nil
}

// pattern says p is the one pattern a wall writes: a plain folder, then a
// last part with "*" in it, no other pattern character, and not "*" alone,
// so it never stands for a whole folder (exact).
func pattern(p string) error {
	dir, base := filepath.Dir(p), filepath.Base(p)
	if err := plain(dir); err != nil {
		return err
	}
	if strings.ContainsAny(base, "?[]") || strings.Trim(base, "*") == "" || filepath.Join(dir, base) != p {
		return ErrPattern
	}
	return nil
}

// isPattern says entry is a pattern entry (pattern).
func isPattern(entry string) bool { return strings.Contains(filepath.Base(entry), "*") }

package run

import (
	"path/filepath"
	"strings"
)

// tempEnv are the variables a program reads its temp folder from: POSIX's,
// Windows-born tools', Python's (tempfile reads TMPDIR, TEMP and TMP), Go's
// build temp, and Claude Code's own (CLAUDE_CODE_TMPDIR).
var tempEnv = []string{"TMPDIR", "TMP", "TEMP", "TEMPDIR", "GOTMPDIR", "CLAUDE_CODE_TMPDIR"}

// tempVars point every temp variable at dir, the turn's own temp
// folder, ending in a slash as macOS's own TMPDIR does: some tools join a
// name to it with none (macOS tar keeps extended attributes in
// $TMPDIR + "tar.md.XXXXXX", so without the slash it wrote beside the
// folder, which a turn's wall refused up to 0.7.8; seen 2026-12-10 on macOS
// 13, turn t_69a45a245b897187). TMPPREFIX is zsh's: it writes a
// here-document to TMPPREFIX and a random part, default /tmp/zsh, and reads
// no TMPDIR, so in the wall of 0.7.8 every here-document failed ("can't
// create temp file for here document", zsh 5.8.1, macOS 13), and without it
// two turns would share /tmp.
func tempVars(dir string) []string {
	slashed := strings.TrimRight(dir, "/") + "/"
	env := make([]string, 0, len(tempEnv)+1)
	for _, name := range tempEnv {
		env = append(env, name+"="+slashed)
	}
	return append(env, "TMPPREFIX="+filepath.Join(dir, "zsh"))
}

// turnTempVars are tempVars for a turn that starts with env. A GOTMPDIR the
// person set for the runner stays: Go runs what it builds there, so they set
// it where /tmp is mounted noexec, and each build makes a folder of its own in
// it. One equal to TMPDIR is an outer turn's (tempVars).
func turnTempVars(env []string, dir string) []string {
	vars := tempVars(dir)
	if own := envValue(env, "GOTMPDIR"); own != "" && own != envValue(env, "TMPDIR") {
		vars = setEnv(vars, []string{"GOTMPDIR=" + own})
	}
	return vars
}

// envValue is the last value of key in env, or "".
func envValue(env []string, key string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == key {
			v = val
		}
	}
	return v
}

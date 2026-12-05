package run

import (
	"path/filepath"
	"strings"
)

// A Copy turn's tools keep their caches in the session's own cache folder,
// by default: it is in the workspace's state (isolation.CacheDir), never in
// the copy, and goes when the workspace closes, for cleanup and disk. The
// wall does not hold them there: in Copy the person's own cache folders are
// writable too, the documented trade-off (his call, 2026-11-28); Sandbox is
// the mode that protects them.

// cacheEnv are the variables that point a build or a package tool at its
// cache, each set to a folder of the session's own cache. The XDG one covers
// every tool that follows it (uv, pip, pre-commit, and Go's GOCACHE off
// macOS); the rest name the tools whose macOS default is ~/Library/Caches,
// or that read no XDG variable.
var cacheEnv = [][2]string{
	{"XDG_CACHE_HOME", ""},
	{"GOCACHE", "go-build"},
	{"UV_CACHE_DIR", "uv"},
	{"PIP_CACHE_DIR", "pip"},
	{"HOMEBREW_CACHE", "Homebrew"},
	{"npm_config_cache", "npm"},
}

// cacheVars are the variables that send a Copy turn's tools' caches to own,
// the session's own cache folder.
func cacheVars(own string) []string {
	var env []string
	for _, v := range cacheEnv {
		env = append(env, v[0]+"="+filepath.Join(own, v[1]))
	}
	return env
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

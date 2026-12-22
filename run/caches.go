package run

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// A walled turn's tools (Copy and Sandbox) keep their caches in the
// session's own cache folder: it is in the workspace's state
// (isolation.CacheDir), never in the copy, and goes when the workspace
// closes. The wall writes nothing else of the person's home but each agent
// CLI's state (harness.Info.State), so a cache left at its default would be
// refused: every cache variable a measured tool reads points there.

// cacheVar is one variable that points a build or a package tool at its
// cache: Env set to Dir, a folder of the session's own cache, or, with
// Value, to Value, where "{}" is that folder. A Value is a list of
// arguments: it goes after the variable's own value in the turn's
// environment, so the person's own options (a profile, a settings file)
// stay, and the later setting of the cache wins (found in review
// 2026-12-07, t_f7c527f2da15b3d4).
//
// Some tools keep their config in the same folder as their cache, so moving
// the cache hides the config: an alias in ~/.cargo/config.toml became "no
// such command" (found in review 2026-12-07, t_45380dd238dd5747). Links are
// those config files, relative to the tool's own folder: Env's value in the
// runner's environment when it is an absolute path, else Home under HOME.
// Each is linked into Dir at the start of each walled turn (linkCacheConfig),
// so the tool reads the person's file through the link; the wall refuses a
// write through it, and the person's file stays the one copy.
type cacheVar struct {
	Env, Dir, Value string
	Home            string
	Links           []string
	// XDGConfig, when set, is the tool's own folder below XDG_CONFIG_HOME,
	// read in place of Home when the runner's XDG_CONFIG_HOME is an
	// absolute path (Go's os.UserConfigDir off macOS).
	XDGConfig string
}

// cacheEnv are the cache variables a walled turn's tools get. The XDG one
// covers every tool that follows it (uv, pip, pre-commit, and Go's GOCACHE
// off macOS); the rest name the tools whose macOS default is
// ~/Library/Caches or the home, or that read no XDG variable. Measured
// 2026-12-07 with every other home write refused: Go keeps its checksum
// database under $GOPATH/pkg/sumdb, not GOMODCACHE, so GOPATH moves too (and
// with it GOBIN: go install writes the session's cache, never the person's
// ~/go/bin); cargo, pnpm, bun, yarn, Gradle, Maven and Playwright each failed
// or wrote the home without theirs. Go's telemetry counts every run of a Go
// tool in files under os.UserConfigDir()/go/telemetry, which no documented
// variable moves; Go's own test hook TEST_TELEMETRY_DIR does (read in
// cmd/internal/telemetry/telemetry.go, Go 1.27.3, and handed to
// x/telemetry's Start as its folder). Without it one go vet made 60
// refused writes (2026-12-11, macOS 13). The person's mode file (go
// telemetry off) is linked in, so an "off" stays off: a folder with no mode
// file counts, as "local". If a Go release drops the variable, go carries
// on without its counts, as before. Cargo reads
// its config and credentials from CARGO_HOME (doc.rust-lang.org/cargo,
// "Configuration" and "Environment Variables", read 2026-12-07); Gradle its
// gradle.properties and init scripts from GRADLE_USER_HOME
// (docs.gradle.org, "Gradle User Home", read 2026-12-07). Maven's settings
// stay in ~/.m2, since only its repository moves (MAVEN_ARGS).
//
// xcrun_db is a file, not a folder: macOS's xcrun shims (/usr/bin's git,
// make, python3) keep their cache of tool paths there, by default
// DARWIN_USER_TEMP_DIR/xcrun_db, which no TMPDIR moves. The shim still runs
// in a wall when a shell profile puts /usr/bin back ahead of the developer
// tools (wall.MachinePath), and a cache it cannot read or that is stale
// makes it write a new one there, which the wall refuses: 1,266 of 1,659
// unexpected refusals in the record (2026-12-21). xcrun's own verbose log
// (xcrun_verbose=1) names the variable, and with it set the shim wrote its
// cache at that path and nothing in the system's temp folder (measured
// 2026-12-21, macOS 13, Xcode's git 2.37.1). The person's own cache stays
// theirs: a turn reads none of it, as with every other cache here.
var cacheEnv = []cacheVar{
	{Env: "XDG_CACHE_HOME"},
	{Env: "GOCACHE", Dir: "go-build"},
	{Env: "UV_CACHE_DIR", Dir: "uv"},
	{Env: "PIP_CACHE_DIR", Dir: "pip"},
	{Env: "HOMEBREW_CACHE", Dir: "Homebrew"},
	{Env: "npm_config_cache", Dir: "npm"},
	{Env: "GOPATH", Dir: "gopath"},
	{Env: "GOMODCACHE", Dir: "gopath/pkg/mod"},
	{Env: "CARGO_HOME", Dir: "cargo", Home: ".cargo", Links: []string{"config.toml", "config", "credentials.toml", "credentials"}},
	{Env: "PNPM_HOME", Dir: "pnpm"},
	{Env: "BUN_INSTALL_CACHE_DIR", Dir: "bun"},
	{Env: "YARN_GLOBAL_FOLDER", Dir: "yarn-berry"},
	{Env: "GRADLE_USER_HOME", Dir: "gradle", Home: ".gradle", Links: []string{"gradle.properties", "init.d", "init.gradle", "init.gradle.kts"}},
	{Env: "MAVEN_ARGS", Dir: "m2", Value: "-Dmaven.repo.local={}"},
	{Env: "PLAYWRIGHT_BROWSERS_PATH", Dir: "ms-playwright"},
	{Env: "xcrun_db", Dir: "xcrun_db"},
	{Env: "TEST_TELEMETRY_DIR", Dir: "go-telemetry", Home: goTelemetryHome(runtime.GOOS), XDGConfig: goTelemetryXDG(runtime.GOOS), Links: []string{"mode"}},
}

// goTelemetryHome is Go's telemetry folder relative to HOME on goos:
// os.UserConfigDir()/go/telemetry with XDG_CONFIG_HOME unset; only a link
// of its mode file reads it (cacheVar.Links).
func goTelemetryHome(goos string) string {
	if goos == "darwin" {
		return filepath.Join("Library", "Application Support", "go", "telemetry")
	}
	return filepath.Join(".config", "go", "telemetry")
}

// goTelemetryXDG is Go's telemetry folder below XDG_CONFIG_HOME on goos:
// os.UserConfigDir reads that variable off macOS only (found in review
// 2026-12-11: a person's "off" there was not linked in).
func goTelemetryXDG(goos string) string {
	if goos == "darwin" {
		return ""
	}
	return filepath.Join("go", "telemetry")
}

// cacheVars are the variables that send a walled turn's tools' caches to
// own, the session's own cache folder; env is the turn's environment, whose
// values a Value goes after. A Value is a list of arguments its
// tool splits on spaces (mvn 3.9.9 expands $MAVEN_ARGS unquoted, and no
// quoting survives that), so where the folder's path holds a space it is
// left unset: the tool then writes its default, which the wall refuses,
// and fails visibly, never with a cut path as an argument (found in review
// 2026-12-07).
func cacheVars(own string, env []string) []string {
	var out []string
	for _, v := range cacheEnv {
		dir := filepath.Join(own, v.Dir)
		if v.Value != "" {
			if strings.ContainsAny(dir, " \t\n") {
				continue
			}
			dir = strings.ReplaceAll(v.Value, "{}", dir)
			if was := strings.TrimSpace(envValue(env, v.Env)); was != "" {
				dir = was + " " + dir
			}
		}
		out = append(out, v.Env+"="+dir)
	}
	return out
}

// linkCacheConfig links each cache's config files (cacheVar.Links) from the
// tool's own folder, as hostEnv (the runner's environment) names it, into
// its folder of own. A file the person does not have is not linked. A turn
// writes inside own, so it may put a link in a tool's folder there: every
// step goes through an os.Root at own itself, so no link is followed out of
// it, not even to a sibling cache of another workspace (found in review
// 2026-12-07, t_ee33f8850732ec63: a root at own's parent let a link
// cargo -> ../ws_b/cargo through). The turn cannot write own's parent, so
// own itself is the runner's; it is still checked to be a folder, not a
// link, before the root opens it (as newToolsFolder; the agy case found in
// review 2026-12-06).
func linkCacheConfig(own string, hostEnv []string) error {
	if fi, err := os.Lstat(own); err != nil || !fi.IsDir() {
		return errCacheNotAFolder
	}
	r, err := os.OpenRoot(own)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, v := range cacheEnv {
		if len(v.Links) == 0 {
			continue
		}
		real := envValue(hostEnv, v.Env)
		if xdg := envValue(hostEnv, "XDG_CONFIG_HOME"); !filepath.IsAbs(real) && v.XDGConfig != "" && filepath.IsAbs(xdg) {
			real = filepath.Join(xdg, v.XDGConfig)
		}
		if !filepath.IsAbs(real) {
			home := envValue(hostEnv, "HOME")
			if !filepath.IsAbs(home) {
				continue
			}
			real = filepath.Join(home, v.Home)
		}
		dir := v.Dir
		if err := r.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := linkIn(r, dir, real, v.Links); err != nil {
			return err
		}
	}
	return nil
}

// errCacheNotAFolder is a session's cache that is not a folder of its own.
var errCacheNotAFolder = errors.New("the session's cache is not a folder")

// tempEnv are the variables a program reads its temp folder from: POSIX's,
// Windows-born tools', Python's (tempfile reads TMPDIR, TEMP and TMP), Go's
// build temp, and Claude Code's own, which srt also hands on as the
// command's TMPDIR (CLAUDE_CODE_TMPDIR).
var tempEnv = []string{"TMPDIR", "TMP", "TEMP", "TEMPDIR", "GOTMPDIR", "CLAUDE_CODE_TMPDIR"}

// tempVars point every temp variable at dir, a walled turn's own temp
// folder, ending in a slash as macOS's own TMPDIR does: some tools join a
// name to it with none (macOS tar keeps extended attributes in
// $TMPDIR + "tar.md.XXXXXX", so without the slash it wrote beside the
// folder, which the wall refuses; seen 2026-12-10 on macOS 13, turn
// t_69a45a245b897187). TMPPREFIX is zsh's: it writes a here-document to
// TMPPREFIX and a random part, default /tmp/zsh, and reads no TMPDIR, so
// in a wall every here-document failed ("can't create temp file for here
// document", zsh 5.8.1, macOS 13).
func tempVars(dir string) []string {
	slashed := strings.TrimRight(dir, "/") + "/"
	env := make([]string, 0, len(tempEnv)+1)
	for _, name := range tempEnv {
		env = append(env, name+"="+slashed)
	}
	return append(env, "TMPPREFIX="+filepath.Join(dir, "zsh"))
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

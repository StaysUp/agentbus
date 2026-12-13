package run

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A cache that holds its tool's config gets the person's config files
// linked in, from the folder the tool's variable names, else its default
// under HOME: a Cargo alias kept working (found in review 2026-12-07,
// t_45380dd238dd5747). A file the person lacks is not linked, and a link a
// turn left at that name is replaced.
func TestCacheConfigIsLinkedIn(t *testing.T) {
	home, own, moved := t.TempDir(), t.TempDir(), t.TempDir()
	for _, f := range []string{".cargo/config.toml", ".gradle/gradle.properties", ".gradle/init.d/a.gradle"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(home, f)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(moved, "config.toml"), []byte("moved"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(own, "cargo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(own, "cargo", "config.toml")); err != nil {
		t.Fatal(err)
	}
	if err := linkCacheConfig(own, []string{"HOME=" + home}); err != nil {
		t.Fatal(err)
	}
	for link, want := range map[string]string{
		"cargo/config.toml":        filepath.Join(home, ".cargo/config.toml"),
		"gradle/gradle.properties": filepath.Join(home, ".gradle/gradle.properties"),
		"gradle/init.d":            filepath.Join(home, ".gradle/init.d"),
	} {
		if got, err := os.Readlink(filepath.Join(own, link)); err != nil || got != want {
			t.Errorf("%s links to %q (%v), want %s", link, got, err, want)
		}
	}
	for _, none := range []string{"cargo/credentials.toml", "cargo/config", "gradle/init.gradle"} {
		if _, err := os.Lstat(filepath.Join(own, none)); !os.IsNotExist(err) {
			t.Errorf("%s is there, though the person has none: %v", none, err)
		}
	}
	// CARGO_HOME, set on the runner, is where cargo's config is.
	if err := linkCacheConfig(own, []string{"HOME=" + home, "CARGO_HOME=" + moved}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.Readlink(filepath.Join(own, "cargo/config.toml")); got != filepath.Join(moved, "config.toml") {
		t.Errorf("with CARGO_HOME set, config.toml links to %q", got)
	}
}

// A turn writes its cache, so it may leave a link in a tool's folder there,
// or in the cache's place: no config is linked through either, and nothing
// lands in the folder the link names.
func TestCacheConfigNotThroughLink(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".cargo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".cargo/config.toml"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"cache", "cache/cargo"} {
		parent, project := t.TempDir(), t.TempDir()
		own := filepath.Join(parent, "cache")
		if at != "cache" {
			if err := os.Mkdir(own, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(project, filepath.Join(parent, at)); err != nil {
			t.Fatal(err)
		}
		if err := linkCacheConfig(own, []string{"HOME=" + home}); err == nil {
			t.Errorf("a link at %s: the config was linked through it", at)
		}
		if left, _ := os.ReadDir(project); len(left) != 0 {
			t.Errorf("a link at %s: the folder it names holds %v", at, left)
		}
	}
	// A link in one workspace's cache to another's, beside it under the
	// same parent: nothing is linked into the other workspace's cache
	// (found in review 2026-12-07, t_ee33f8850732ec63).
	parent := t.TempDir()
	own, other := filepath.Join(parent, "ws_a"), filepath.Join(parent, "ws_b")
	for _, d := range []string{own, filepath.Join(other, "cargo")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../ws_b/cargo", filepath.Join(own, "cargo")); err != nil {
		t.Fatal(err)
	}
	if err := linkCacheConfig(own, []string{"HOME=" + home}); err == nil {
		t.Errorf("a link to another workspace's cache: the config was linked through it")
	}
	if left, _ := os.ReadDir(filepath.Join(other, "cargo")); len(left) != 0 {
		t.Errorf("another workspace's cache gained %v", left)
	}
}

// MAVEN_ARGS is split on spaces by mvn, so a cache folder with a space in
// its path leaves it unset rather than handing Maven a cut path; every
// other variable still points into the cache.
func TestMavenArgsNotSplitOnASpace(t *testing.T) {
	got := cacheVars("/tmp/session cache", nil)
	for _, kv := range got {
		if strings.HasPrefix(kv, "MAVEN_ARGS=") {
			t.Errorf("MAVEN_ARGS set with a spaced path: %q", kv)
		}
	}
	if !slices.Contains(got, "CARGO_HOME=/tmp/session cache/cargo") {
		t.Errorf("CARGO_HOME lost with a spaced path: %q", got)
	}
	if !slices.Contains(cacheVars("/tmp/cache", nil), "MAVEN_ARGS=-Dmaven.repo.local=/tmp/cache/m2") {
		t.Errorf("MAVEN_ARGS without a space: %q", cacheVars("/tmp/cache", nil))
	}
	// The person's own Maven options stay, and the cache's setting comes
	// after them, so it is the one Maven takes (found in review 2026-12-07).
	own := cacheVars("/tmp/cache", []string{"MAVEN_ARGS=-Pteam -s /config/team-settings.xml"})
	if !slices.Contains(own, "MAVEN_ARGS=-Pteam -s /config/team-settings.xml -Dmaven.repo.local=/tmp/cache/m2") {
		t.Errorf("the person's MAVEN_ARGS were not kept: %q", own)
	}
}

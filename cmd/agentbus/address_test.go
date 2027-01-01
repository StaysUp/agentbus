package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// -url is a setting of up and server, not of a runner, and an address that
// is no clean origin stops the start before anything is written, in plain
// words.
func TestURLFlag(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"up", "server"} {
		var b bytes.Buffer
		c, ok := parse([]string{mode, "-url", "https://control.example"}, t.TempDir(), &b)
		if !ok || c.url != "https://control.example" {
			t.Errorf("%s -url: %v %q %s", mode, ok, c.url, b.String())
		}
	}
	var b bytes.Buffer
	if _, ok := parse([]string{"runner", "-server", "http://127.0.0.1:1", "-url", "https://control.example"}, t.TempDir(), &b); ok || !strings.Contains(b.String(), "not defined: -url") {
		t.Errorf("runner -url: %v %s", ok, b.String())
	}
	for _, bad := range []string{"control.example", "https://control.example/", "https://Control.example", "https://control.example.", "https://control.example:443", "https://control.example/?t=1", "javascript:alert(1)"} {
		home := t.TempDir() + "/data"
		_, err := start(config{listen: "127.0.0.1:0", url: bad, home: home, logf: t.Logf})
		if err == nil || !strings.Contains(err.Error(), "-url ") || !strings.Contains(err.Error(), "such as https://control.example") {
			t.Errorf("-url %q: %v", bad, err)
		}
		if _, serr := os.Stat(home); serr == nil {
			t.Errorf("-url %q: the data folder was made", bad)
		}
	}
}

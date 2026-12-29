//go:build integration

package isolation

import (
	"context"
	"testing"
)

// A diff and its counts are git's (workspace.UnifiedCount, tested there):
// this package's unified passes them on.
func TestUnified(t *testing.T) {
	d, err := unified(context.Background(), "f", []byte("a\nb\n"), []byte("a\nnew\nb\n"), "modified")
	if err != nil || d != "--- a/f\n+++ b/f\n@@ -1,2 +1,3 @@\n a\n+new\n b\n" {
		t.Fatalf("unified: %q %v", d, err)
	}
}

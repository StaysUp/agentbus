package proctag

import "testing"

func TestStartOf(t *testing.T) {
	line := "1234 (a) b (c)) S 1 1234 1234 0 -1 4194560 100 0 0 0 0 0 0 0 20 0 1 0 98765 1000 10"
	if n, ok := startOf(line); !ok || n != 98765 {
		t.Fatalf("startOf = %d %t, want 98765", n, ok)
	}
	zombie := "1234 (a) Z 1 1234 1234 0 -1 4194560 100 0 0 0 0 0 0 0 20 0 1 0 98765 1000 10"
	if _, ok := startOf(zombie); ok {
		t.Fatal("a zombie read as running")
	}
	if _, ok := startOf("1234 (a"); ok {
		t.Fatal("a cut line read")
	}
}

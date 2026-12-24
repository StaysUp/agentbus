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
	for _, ended := range []string{
		"1234 (a) Z 1 1234 1234 0 -1 4194560 100 0 0 0 0 0 0 0 20 0 0 0 98765 1000 10",
		"1234 (a) X 1 1234 1234 0 -1 4194560 100 0 0 0 0 0 0 0 20 0 3 0 98765 1000 10",
	} {
		if _, ok := startOf(ended); ok {
			t.Fatalf("read as running: %s", ended)
		}
	}
	// Its main thread exited, and it has two others.
	threads := "1234 (a) Z 1 1234 1234 0 -1 4194560 100 0 0 0 0 0 0 0 20 0 3 0 98765 1000 10"
	if n, ok := startOf(threads); !ok || n != 98765 {
		t.Fatalf("a process whose other threads run read as ended: %d %t", n, ok)
	}
	if _, ok := startOf("1234 (a"); ok {
		t.Fatal("a cut line read")
	}
}

package isolation

import (
	"errors"
	"runtime"
	"testing"
)

// What a backend says its new copy offers (Offers) is what the copy does:
// an overlay answers ErrNoUpdate and ErrNoRestore (a copy's own private git
// is checked in offers_integration_test.go). OffersOf answers for each
// method a runner reports, by the backend that makes it.
func TestOffersSayWhatTheCopyDoes(t *testing.T) {
	if o := (overlayBackend{}).Offers(); o != (Offered{}) {
		t.Fatalf("overlay offers %+v, want nothing", o)
	}
	if runtime.GOOS == "linux" {
		s := &Space{Backend: Overlay}
		if _, err := (overlayBackend{}).UpdateFrom(s, "", nil, false); !errors.Is(err, ErrNoUpdate) {
			t.Fatalf("overlay UpdateFrom: %v, want ErrNoUpdate", err)
		}
		if _, err := (overlayBackend{}).UpdateInTurn(s, "", nil); !errors.Is(err, ErrNoUpdate) {
			t.Fatalf("overlay UpdateInTurn: %v, want ErrNoUpdate", err)
		}
		if err := (overlayBackend{}).RestoreTo(s, "base"); !errors.Is(err, ErrNoRestore) {
			t.Fatalf("overlay RestoreTo: %v, want ErrNoRestore", err)
		}
	}

	want := Offered{Update: true, Discard: true, FileByFile: true}
	if o := (copyBackend{}).Offers(); o != want {
		t.Fatalf("copy offers %+v, want %+v", o, want)
	}
	for method, b := range map[string]Backend{MethodOverlay: overlayBackend{}, MethodClone: copyBackend{}, MethodReflink: copyBackend{}, MethodCopy: copyBackend{}} {
		if o, ok := OffersOf(method); !ok || o != b.Offers() {
			t.Fatalf("OffersOf(%q) = %+v, %t; want %s's %+v", method, o, ok, b.Name(), b.Offers())
		}
	}
	if _, ok := OffersOf(""); ok {
		t.Fatal("OffersOf of no method answered")
	}
	if o := Pick().Offers(); runtime.GOOS == "linux" && o != (Offered{}) {
		t.Fatalf("auto on Linux offers %+v, want the overlay's", o)
	}
}

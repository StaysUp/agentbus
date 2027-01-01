package queue

import (
	"strings"
	"testing"
)

func walls(levels ...string) *Capabilities {
	return &Capabilities{Wall: &WallReport{Engine: "srt", Version: "0.0.83", Levels: levels, InPlace: true}}
}

// The wall report is bounded.
func TestWallReportWire(t *testing.T) {
	if msg := (Capabilities{Wall: &WallReport{Engine: "srt", Problem: strings.Repeat("x", 513)}}).Check(); msg == "" {
		t.Fatal("a 513-byte problem passed the check")
	}
	if msg := (Capabilities{Wall: &WallReport{Engine: "srt", Levels: []string{strings.Repeat("x", 33)}}}).Check(); msg == "" {
		t.Fatal("a 33-byte level passed the check")
	}
	if msg := walls("copy").Check(); msg != "" {
		t.Fatalf("a plain report: %s", msg)
	}
}

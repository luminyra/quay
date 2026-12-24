package main

import (
	"path/filepath"
	"testing"
)

// A second run ends before it touches what the first one has.
func TestClaim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	if err := claim(path); err != nil {
		t.Fatal(err)
	}
	if first := held; claim(path) == nil || held != first {
		t.Fatal("two runs at once")
	}
	held.Close()
	if err := claim(path); err != nil {
		t.Errorf("after the first run: %v", err)
	}
}

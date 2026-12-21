package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPreferencesRoundTrip(t *testing.T) {
	p := defaultPreferences()
	p.Favorites = []string{shortShareKey()}
	p.Graphs["network"] = graphPreference{30, true, false, true, "latency"}
	if !validPreferences(p) {
		t.Fatal("valid preferences rejected")
	}
	path := filepath.Join(t.TempDir(), "prefs.json")
	if e := os.WriteFile(path, []byte(`{"Version":99}`), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := readPreferences(path); e == nil {
		t.Fatal("invalid version accepted")
	}
	p.Graphs["network"] = graphPreference{999, true, false, true, "latency"}
	if validPreferences(p) {
		t.Fatal("invalid duration accepted")
	}
}
func TestPreferencesMissing(t *testing.T) {
	p, e := readPreferences(filepath.Join(t.TempDir(), "missing"))
	if e != nil || !validPreferences(p) {
		t.Fatalf("invalid defaults: %v", e)
	}
}

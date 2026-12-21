package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAutomaticLibrary(t *testing.T) {
	root := t.TempDir()
	game := filepath.Join(root, "Game Backup")
	if err := os.Mkdir(game, 0700); err != nil {
		t.Fatal(err)
	}
	base, output := automaticLibrary(root, "Game Backup.zip")
	if base != game || output != root {
		t.Fatalf("parent selection: %q %q", base, output)
	}
	base, output = automaticLibrary(game, "Game Backup.tar.zst")
	if base != game || output != filepath.Join(root, "Magis Bridge Downloads") {
		t.Fatalf("game selection: %q %q", base, output)
	}
	base, output = automaticLibrary(root, "Different.zip")
	if base != "" || output != root {
		t.Fatalf("unmatched: %q %q", base, output)
	}
}

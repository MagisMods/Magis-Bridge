package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestReleaseVersions(t *testing.T) {
	for tag, want := range map[string]bool{"v1.1.1": true, "v1.1.0": false, "v1.10.0": true, "v1.0.99": false, "v1.2.0-beta": false, "../x": false} {
		if newer(tag, "v1.1.0") != want {
			t.Fatal(tag)
		}
	}
}
func TestProjection(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "a.txt"), make([]byte, 1<<20), 0600); err != nil {
		t.Fatal(err)
	}
	p, e := project(context.Background(), d)
	if e != nil || p.Direct != 1<<20 || p.Store < p.Direct || p.Zip >= p.Direct || p.Zstd >= p.Direct {
		t.Fatal(p, e)
	}
}

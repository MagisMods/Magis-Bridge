package main

import (
	"strings"
	"testing"
)

func TestShareKeys(t *testing.T) {
	for i := 0; i < 100; i++ {
		k := shortShareKey()
		if len(k) != 22 || !validShareKey(k) {
			t.Fatal(k)
		}
	}
	if !validShareKey(strings.Repeat("a", 48)) || validShareKey("../bad") {
		t.Fatal("legacy validation")
	}
}

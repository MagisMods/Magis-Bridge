package main

import (
	"math"
	"testing"
	"time"
)

func TestGraphSamples(t *testing.T) {
	now := time.Now().UnixMilli()
	if !validSamples([]graphSample{{Time: now, Upload: 1, Download: 2}}) {
		t.Fatal("valid sample rejected")
	}
	if validSamples([]graphSample{{Time: now}, {Time: now}}) {
		t.Fatal("duplicate time accepted")
	}
	if validSamples([]graphSample{{Time: now, Upload: math.NaN()}}) {
		t.Fatal("NaN accepted")
	}
}

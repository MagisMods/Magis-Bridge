package main

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestThrottleRate(t *testing.T) {
	for _, target := range []float64{2 << 20, 200 << 20} {
		l := newThrottle()
		l.set(target)
		start, total := time.Now(), 0
		for time.Since(start) < time.Second {
			if e := l.wait(context.Background(), 64<<10); e != nil {
				t.Fatal(e)
			}
			total += 64 << 10
		}
		got := float64(total) / time.Since(start).Seconds()
		if got < target*.85 || got > target*1.15 {
			t.Fatalf("limit %.0f measured %.0f", target, got)
		}
	}
	l := newThrottle()
	l.set(1024)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if l.wait(ctx, 1<<20) == nil {
		t.Fatal("wait ignored cancellation")
	}
	l.set(0)
	if l.wait(context.Background(), 1<<30) != nil {
		t.Fatal("unlimited")
	}
}
func TestGovernor(t *testing.T) {
	g := governor{}
	const link = 10e6
	if g.step(1000, 0, true) != 0 {
		t.Fatal("limited before any baseline")
	}
	rate := g.step(link, 0, true)
	for range 20 {
		rate = g.step(min(rate, link), 80*time.Millisecond, true)
	}
	if rate > link/4 || rate < governorFloor {
		t.Fatal("did not yield to latency", rate)
	}
	low := rate
	for range 60 {
		rate = g.step(min(rate, link), 0, true)
	}
	if rate < low*3 {
		t.Fatal("did not recover", low, rate)
	}
	g = governor{}
	for range 50 {
		rate = g.step(max(rate, link), 0, false)
	}
	for range 200 {
		rate = g.step(rate, 0, false)
	}
	if rate != link/2 {
		t.Fatal("fixed share drifted", rate)
	}
}
func TestNetworkSettings(t *testing.T) {
	d := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", d)
	t.Setenv("AppData", d)
	old := currentSettings()
	defer applySettings(old)
	save := func(body string) int {
		w := httptest.NewRecorder()
		settingsAction(w, httptest.NewRequest("POST", "/", strings.NewReader(body)), "network-save")
		return w.Code
	}
	for _, bad := range []string{`{"Version":1,"UploadMbps":-1}`, `{"Version":1,"PeerMbps":0.01}`, `{"Version":2}`, `x`} {
		if save(bad) != 400 {
			t.Fatal("accepted", bad)
		}
	}
	if save(`{"Version":1,"UploadMbps":24,"Gaming":true}`) != 200 || bandwidth.upCap != 3e6 {
		t.Fatal("not applied", bandwidth.upCap)
	}
	applySettings(netSettings{Version: 1})
	loadSettings()
	if c := currentSettings(); c.UploadMbps != 24 || !c.Gaming || c.Swarm || c.KeepSeeding {
		t.Fatal("not restored", c)
	}
	path, _ := settingsPath()
	os.WriteFile(path, []byte("{damaged"), 0600)
	loadSettings()
	if currentSettings() != (netSettings{Version: 1}) {
		t.Fatal("damaged settings")
	}
}

func TestLaneTuner(t *testing.T) {
	run := func(speed func(lanes int) float64, capped bool) int {
		tune, lanes := laneTuner{}, 1
		for range 12 {
			lanes = tune.step(speed(lanes), lanes, capped)
			if lanes < 1 || lanes > maxLanes {
				t.Fatal("lanes out of range", lanes)
			}
		}
		return lanes
	}
	if n := run(func(l int) float64 { return float64(l) * 1e6 }, false); n != maxLanes {
		t.Fatal("lossy link should use every lane", n)
	}
	if n := run(func(int) float64 { return 1e7 }, false); n != 1 {
		t.Fatal("clean link should keep one lane", n)
	}
	if n := run(func(l int) float64 { return float64(l) * 1e6 }, true); n != 1 {
		t.Fatal("capped transfer should keep one lane", n)
	}
}

func TestFileGraphs(t *testing.T) {
	d := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", d)
	t.Setenv("AppData", d)
	key := shortShareKey()
	links[key] = &publication{savedShare: savedShare{Key: key}}
	defer delete(links, key)
	call := func(action, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		graphHistoryAction(w, httptest.NewRequest("POST", "/", strings.NewReader(body)), action)
		return w
	}
	if w := call("graph-files-save", `{"`+key+`":[{"time":5,"rate":1.5},{"time":9,"rate":2}]}`); w.Code != 204 {
		t.Fatal(w.Code)
	}
	b, _ := os.ReadFile(d + "/MagisBridge/graph-files.json")
	if len(b) == 0 || strings.Contains(string(b), key) {
		t.Fatal("share key written to disk")
	}
	if got := call("graph-files-get", "").Body.String(); !strings.Contains(got, key) || !strings.Contains(got, "1.5") {
		t.Fatal(got)
	}
	if call("graph-files-save", `{"../x":[]}`).Code != 400 || call("graph-files-save", `{"`+key+`":[{"time":9,"rate":1},{"time":5,"rate":1}]}`).Code != 400 {
		t.Fatal("invalid samples accepted")
	}
}

func TestBetaUpdates(t *testing.T) {
	for tag, want := range map[string]bool{"v1.5.2": true, "v1.5.3": true, "v1.5.1": false} {
		if newer(tag, "v1.5.2-beta") != want {
			t.Fatal(tag)
		}
	}
}

func TestPreviewUpdates(t *testing.T) {
	for tag, want := range map[string]bool{"v1.2.0": true, "v1.2.1": true, "v1.1.9": false} {
		if newer(tag, "v1.2.0-preview") != want {
			t.Fatal(tag)
		}
	}
}

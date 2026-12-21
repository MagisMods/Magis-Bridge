package main

import (
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func cpuTime() time.Duration {
	var r syscall.Rusage
	syscall.Getrusage(0, &r)
	return time.Duration(r.Utime.Nano() + r.Stime.Nano())
}

// TestCPUCost measures processor time for both ends of one download. Set
// CPUCOST=1 to run it.
func TestCPUCost(t *testing.T) {
	if os.Getenv("CPUCOST") == "" {
		t.Skip()
	}
	const size = 240 << 20
	for _, kind := range strings.Fields(os.Getenv("KINDS")) {
		for _, path := range strings.Fields(os.Getenv("PATHS")) {
			dir := t.TempDir()
			t.Setenv("MAGIS_LOCAL_TEST", "yes")
			src := filepath.Join(dir, "game.bin")
			f, _ := os.Create(src)
			g := rand.NewChaCha8([32]byte{1})
			b := make([]byte, 1<<20)
			for range size >> 20 {
				g.Read(b)
				if kind == "text" {
					for i := range b {
						b[i] = "etaoin shrdlu"[b[i]%13]
					}
				}
				f.Write(b)
			}
			f.Close()
			applySettings(netSettings{Version: 1, Swarm: path == "swarm"})
			info, _ := os.Stat(src)
			hash, _ := digest(src, make(chan struct{}))
			mu.Lock()
			key := shortShareKey()
			p := &publication{savedShare: savedShare{Key: key, Hash: hash, Name: "game.bin"}, activity: &activity{}, track: newTracker(key, hash, "", len(blockHashes))}
			p.handler = downloadTest(src, key, info, hash)
			links[key] = p
			mu.Unlock()
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if path != "quic" && (strings.HasSuffix(r.URL.Path, "/quic") || strings.HasSuffix(r.URL.Path, "/rtc")) {
					http.Error(w, "blocked", 503)
					return
				}
				routeShare(w, r)
			}))
			old := http.DefaultTransport
			http.DefaultTransport = srv.Client().Transport
			c, at := cpuTime(), time.Now()
			if e := nativeReceive(timeout(t, 5*time.Minute), srv.URL+"/"+key+"/", t.TempDir()); e != nil {
				t.Fatal(e)
			}
			used, took := cpuTime()-c, time.Since(at)
			t.Logf("%-6s %-5s %6.0f MB/s  %5.2f CPU seconds per GB", kind, path, size/1e6/took.Seconds(), used.Seconds()/(size/1e9))
			http.DefaultTransport = old
			srv.CloseClientConnections()
			srv.Close()
			mu.Lock()
			delete(links, key)
			mu.Unlock()
		}
	}
}

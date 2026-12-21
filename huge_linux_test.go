package main

import (
	"context"
	"encoding/binary"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// TestHugeTransfer moves a real file of LARGEGB gigabytes, stops halfway and
// resumes. It needs twice that much free space in TMPDIR.
func TestHugeTransfer(t *testing.T) {
	gb, _ := strconv.Atoi(os.Getenv("LARGEGB"))
	if gb == 0 {
		t.Skip()
	}
	t.Setenv("MAGIS_LOCAL_TEST", "yes")
	dir := t.TempDir()
	src := filepath.Join(dir, "game.bin")
	f, e := os.Create(src)
	if e != nil {
		t.Fatal(e)
	}
	g := rand.NewChaCha8([32]byte{3})
	b := make([]byte, 8<<20)
	g.Read(b)
	for i := range gb * 128 { // every piece differs, without generating it all
		for at := 0; at < len(b); at += 4096 {
			binary.LittleEndian.PutUint64(b[at:], uint64(i))
		}
		if _, e = f.Write(b); e != nil {
			t.Fatal(e)
		}
	}
	f.Write([]byte("tail"))
	f.Close()
	old := activeSettings.Load()
	applySettings(netSettings{Version: 1, Swarm: true})
	defer func() {
		if old != nil {
			applySettings(*old)
		}
	}()
	info, _ := os.Stat(src)
	hash, e := digest(src, make(chan struct{}))
	if e != nil {
		t.Fatal(e)
	}
	key := shortShareKey()
	mu.Lock()
	links[key] = &publication{savedShare: savedShare{Key: key, Hash: hash, Name: "game.bin"}, activity: &activity{}, track: newTracker(key, hash, "", len(blockHashes)), handler: downloadTest(src, key, info, hash)}
	mu.Unlock()
	srv := httptest.NewTLSServer(http.HandlerFunc(routeShare))
	defer srv.Close()
	defer srv.CloseClientConnections()
	was := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = was }()
	out := filepath.Join(dir, "out")
	os.Mkdir(out, 0700)
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		for ctx.Err() == nil {
			if st := nativeJob.state(); st.Total > 0 && st.Done > st.Total/2 {
				stop()
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	at := time.Now()
	if nativeReceive(ctx, srv.URL+"/"+key+"/", out) == nil {
		t.Fatal("was not interrupted")
	}
	half := received.Load()
	t.Logf("stopped after %.1f GB in %v", float64(half)/1e9, time.Since(at).Round(time.Second))
	at = time.Now()
	if e = nativeReceive(context.Background(), srv.URL+"/"+key+"/", out); e != nil {
		t.Fatal(e)
	}
	total := received.Load()
	var r syscall.Rusage
	syscall.Getrusage(0, &r)
	t.Logf("resumed and verified in %v; %.2f GB received for a %.2f GB file; peak memory %d MB", time.Since(at).Round(time.Second), float64(total)/1e9, float64(info.Size())/1e9, r.Maxrss>>10)
	if total > info.Size()+info.Size()/50 {
		t.Fatal("resume downloaded too much again")
	}
}

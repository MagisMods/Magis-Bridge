package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestQUICDownload(t *testing.T) {
	testAdapter = &loopAdapter{}
	defer func() { testAdapter = nil }()
	data := make([]byte, 2*chunkSize+8192)
	rand.Read(data[chunkSize:])
	path := t.TempDir() + "/game.bin"
	if e := os.WriteFile(path, data, 0600); e != nil {
		t.Fatal(e)
	}
	info, _ := os.Stat(path)
	old, v := blockHashes, currentZip
	defer func() { blockHashes, currentZip = old, v }()
	currentZip = nil
	blockHashes = nil
	for i := 0; i < len(data); i += chunkSize {
		blockHashes = append(blockHashes, fmt.Sprintf("%x", sha256.Sum256(data[i:min(i+chunkSize, len(data))])))
	}
	key := token()
	p := &publication{savedShare: savedShare{Key: key}, handler: downloadTest(path, key, info, fmt.Sprintf("%x", sha256.Sum256(data)))}
	links[key] = p
	defer delete(links, key)
	var plain atomic.Int32
	var offline, blockRTC atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if blockRTC.Load() && r.URL.Path == "/"+key+"/rtc" {
			http.Error(w, "unavailable", 503)
			return
		}
		if offline.Load() && r.URL.Path == "/"+key+"/quic" {
			http.Error(w, "unavailable", 503)
			return
		}
		if r.URL.Path == "/"+key+"/data" {
			plain.Add(1)
		}
		routeShare(w, r)
	}))
	defer srv.Close()
	saved := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = saved }()
	out := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if e := nativeReceive(ctx, srv.URL+"/"+key+"/", out); e != nil {
		t.Fatal(e)
	}
	got, e := os.ReadFile(out + "/game.bin")
	if e != nil || !bytes.Equal(got, data) || plain.Load() != 0 || nativeJob.Status.Route != "Direct QUIC" {
		t.Fatal("route", nativeJob.Status.Route, plain.Load(), e)
	}
	if p.switches.Load() == 0 {
		t.Fatal("missing encoding transition")
	}
	offline.Store(true)
	out = t.TempDir()
	if e := nativeReceive(ctx, srv.URL+"/"+key+"/", out); e != nil {
		t.Fatal(e)
	}
	got, e = os.ReadFile(out + "/game.bin")
	if e != nil || !bytes.Equal(got, data) || plain.Load() != 0 || nativeJob.Status.Route != "WebRTC" {
		t.Fatal("native WebRTC failed", e, nativeJob.Status.Route, plain.Load())
	}
	blockRTC.Store(true)
	out = t.TempDir()
	if e := nativeReceive(ctx, srv.URL+"/"+key+"/", out); e != nil {
		t.Fatal(e)
	}
	got, e = os.ReadFile(out + "/game.bin")
	if e != nil || !bytes.Equal(got, data) || plain.Load() == 0 || nativeJob.Status.Route != "HTTPS fallback" {
		t.Fatal("fallback failed", e)
	}
}

type loopAdapter struct{ stdnet.Net }

func (loopAdapter) Interfaces() ([]*transport.Interface, error) {
	i := transport.NewInterface(net.Interface{Name: "lo", Flags: net.FlagUp | net.FlagLoopback, Index: 1, MTU: 65536})
	i.AddAddress(&net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)})
	return []*transport.Interface{i}, nil
}

func TestWebDemo(t *testing.T) {
	if os.Getenv("WEBTEST") != "yes" {
		t.Skip()
	}
	testAdapter = &loopAdapter{}
	defer func() { testAdapter = nil }()
	root := t.TempDir() + "/Game"
	os.Mkdir(root, 0700)
	data := make([]byte, chunkSize+9000)
	rand.Read(data)
	os.WriteFile(root+"/demo.bin", data, 0600)
	v, e := prepareFolder(root, nil)
	if e != nil {
		t.Fatal(e)
	}
	currentZip = v
	defer func() { currentZip = nil }()
	i, _ := os.Stat(root)
	key := token()
	p := &publication{savedShare: savedShare{Key: key}, handler: downloadTest("Game.zip", key, i, fmt.Sprintf("%x", v.whole.Sum(nil)))}
	links[key] = p
	defer delete(links, key)
	srv := httptest.NewServer(http.HandlerFunc(routeShare))
	defer srv.Close()
	os.WriteFile("../rtc.url", []byte(srv.URL+"/"+key+"/"), 0600)
	time.Sleep(120 * time.Second)
}

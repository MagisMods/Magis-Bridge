package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSignedUpdate(t *testing.T) {
	d := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", d)
	t.Setenv("AppData", d)
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	_, wrong, _ := ed25519.GenerateKey(rand.Reader)
	oldKey, oldBase, oldVersion, oldTransport := updateKey, releaseBase, buildVersion, http.DefaultTransport
	defer func() {
		updateKey, releaseBase, buildVersion, http.DefaultTransport = oldKey, oldBase, oldVersion, oldTransport
	}()
	buildVersion = "v1.3.0-preview"
	exe := make([]byte, 2<<20)
	rand.Read(exe)
	var raw []byte
	var sig string
	sign := func(k ed25519.PrivateKey, version string, body []byte) {
		raw, _ = json.Marshal(updateManifest{version, hexHash(body), int64(len(body))})
		sig = base64.StdEncoding.EncodeToString(ed25519.Sign(k, append([]byte(updateContext), raw...)))
	}
	served := exe
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Base(r.URL.Path) {
		case "update.json":
			w.Write(raw)
		case "update.json.sig":
			w.Write([]byte(sig))
		case "MagisBridge.exe":
			w.Write(served)
		}
	}))
	defer srv.Close()
	http.DefaultTransport = srv.Client().Transport
	releaseBase = srv.URL + "/"
	p, e := updateFiles()
	if e != nil {
		t.Fatal(e)
	}
	defer clearStaged(p)
	stage := func(tag string) error {
		return stageUpdate(context.Background(), tag, func(int64, int64) {})
	}
	sign(key, "v1.3.1", exe)
	if stage("v1.3.1") == nil {
		t.Fatal("installed without a trusted key")
	}
	updateKey = "AAAA," + base64.StdEncoding.EncodeToString(pub)
	if e := stage("v1.3.1"); e != nil {
		t.Fatal(e)
	}
	if v, e := checkStaged(p); e != nil || v != "v1.3.1" {
		t.Fatal(v, e)
	}
	// Tampering after the download is caught before installation.
	f, _ := os.OpenFile(p.staged, os.O_RDWR, 0)
	f.WriteAt([]byte{exe[9] ^ 1}, 9)
	f.Close()
	if _, e := checkStaged(p); e == nil {
		t.Fatal("altered update accepted")
	}
	refused := func(name string, set func()) {
		clearStaged(p)
		served = exe
		sign(key, "v1.3.1", exe)
		set()
		if stage("v1.3.1") == nil {
			t.Fatal("accepted", name)
		}
		if _, e := os.Lstat(p.staged); e == nil {
			t.Fatal("left a rejected file behind", name)
		}
	}
	refused("wrong key", func() { sign(wrong, "v1.3.1", exe) })
	refused("other version", func() { sign(key, "v1.4.0", exe) })
	refused("edited manifest", func() { raw = []byte(strings.Replace(string(raw), "v1.3.1", "v1.3.1 ", 1)) })
	refused("altered program", func() { served = append([]byte{exe[0] ^ 1}, exe[1:]...) })
	refused("short program", func() { served = exe[:len(exe)-1] })
	refused("downgrade", func() { buildVersion = "v1.3.1" })
	buildVersion = "v1.3.0-preview"
	refused("rolled back version", func() { writeAtomic(p.blocked, []byte("v1.3.1")) })
}

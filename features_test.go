package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func configDir(t testing.TB) string {
	d := t.TempDir()
	if x, ok := t.(*testing.T); ok {
		x.Setenv("XDG_CONFIG_HOME", d)
		x.Setenv("AppData", d)
		x.Setenv("MAGIS_LOCAL_TEST", "yes")
	}
	return d
}

type fakeEntry struct {
	name, body string
	mode       os.FileMode
}

func makeZip(t testing.TB, entries ...fakeEntry) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, x := range entries {
		h := &zip.FileHeader{Name: x.name, Method: zip.Deflate}
		h.SetMode(x.mode | 0600)
		w, e := z.CreateHeader(h)
		if e != nil {
			t.Fatal(e)
		}
		w.Write([]byte(x.body))
	}
	z.Close()
	return b.Bytes()
}
func TestExtract(t *testing.T) {
	d := t.TempDir()
	put := func(name string, b []byte) string {
		p := filepath.Join(d, name)
		if e := os.WriteFile(p, b, 0600); e != nil {
			t.Fatal(e)
		}
		return p
	}
	good := put("Backup.zip", makeZip(t, fakeEntry{"Game/", "", os.ModeDir}, fakeEntry{"Game/a/x.txt", "hello", 0}))
	out, e := extractArchive(context.Background(), good, nil)
	if e != nil || out != filepath.Join(d, "Game") {
		t.Fatal(out, e)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "a", "x.txt")); string(b) != "hello" {
		t.Fatal("contents")
	}
	os.WriteFile(filepath.Join(out, "a", "x.txt"), []byte("mine"), 0600)
	if out, e = extractArchive(context.Background(), good, nil); e != nil || out != filepath.Join(d, "Game (2)") {
		t.Fatal("second extraction", out, e)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "Game", "a", "x.txt")); string(b) != "mine" {
		t.Fatal("existing folder changed")
	}
	bad := map[string][]byte{}
	for _, n := range []string{"../evil.txt", "/abs.txt", `..\evil.txt`, "C:/x.txt", "a/../../x", "NUL.txt", "a/com1", "file.txt:stream", "trail./x", "a//b", "bell\x07"} {
		bad[n] = makeZip(t, fakeEntry{"ok.txt", "ok", 0}, fakeEntry{n, "x", 0})
	}
	bad["case twins"] = makeZip(t, fakeEntry{"A.txt", "1", 0}, fakeEntry{"a.TXT", "2", 0})
	bad["file as folder"] = makeZip(t, fakeEntry{"a", "1", 0}, fakeEntry{"a/b", "2", 0})
	bad["link"] = makeZip(t, fakeEntry{"l", "/etc/passwd", os.ModeSymlink})
	corrupt := makeZip(t, fakeEntry{"x.txt", strings.Repeat("data", 500), 0})
	at := bytes.Index(corrupt, []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint32(corrupt[at+16:], 12345)
	bad["checksum"] = corrupt
	liar := makeZip(t, fakeEntry{"x.txt", strings.Repeat("data", 500), 0})
	binary.LittleEndian.PutUint32(liar[bytes.Index(liar, []byte("PK\x01\x02"))+24:], 10)
	bad["size lie"] = liar
	bad["not a zip"] = []byte("nope")
	n := 0
	for name, b := range bad {
		n++
		p := put("bad.zip", b)
		before, _ := os.ReadDir(d)
		if out, e := extractArchive(context.Background(), p, nil); e == nil {
			t.Fatal("extracted", name, out)
		}
		if after, _ := os.ReadDir(d); len(after) != len(before) {
			t.Fatal("left files behind", name)
		}
	}
	if _, e := os.Stat(filepath.Join(filepath.Dir(d), "evil.txt")); e == nil {
		t.Fatal("escaped")
	}
	pack := func(h ...*tar.Header) []byte {
		var b bytes.Buffer
		z, _ := zstd.NewWriter(&b)
		w := tar.NewWriter(z)
		for _, x := range h {
			w.WriteHeader(x)
			w.Write(make([]byte, x.Size))
		}
		w.Close()
		z.Close()
		return b.Bytes()
	}
	if out, e = extractArchive(context.Background(), put("Mods.tar.zst", pack(&tar.Header{Name: "one", Typeflag: tar.TypeReg, Size: 9}, &tar.Header{Name: "two", Typeflag: tar.TypeReg})), nil); e != nil || filepath.Base(out) != "Mods" {
		t.Fatal(out, e)
	}
	for _, h := range []*tar.Header{{Name: "s", Typeflag: tar.TypeSymlink, Linkname: "/etc"}, {Name: "h", Typeflag: tar.TypeLink, Linkname: "../x"}, {Name: "../up", Typeflag: tar.TypeReg}} {
		if _, e = extractArchive(context.Background(), put("bad.tar.zst", pack(h)), nil); e == nil {
			t.Fatal("tar", h.Name)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = extractArchive(ctx, good, nil); e != context.Canceled {
		t.Fatal(e)
	}
}
func TestSafeNames(t *testing.T) {
	for _, n := range []string{"Game.zip", "Pokémon 日本.txt", "console.log", "com10", "a.b.c", ".hidden"} {
		if !safeName(n) {
			t.Error("refused", n)
		}
	}
	for _, n := range []string{"", ".", "..", "con", "Con.txt", "aux .txt", "LPT9.zip", "COM¹", "a.", "a ", "a\x00b", "a\nb", "x|y", strings.Repeat("a", 241), "\xff"} {
		if safeName(n) {
			t.Errorf("accepted %q", n)
		}
	}
}
func TestDetectVersion(t *testing.T) {
	d := t.TempDir()
	game := filepath.Join(d, "steamapps", "common", "My Game")
	os.MkdirAll(game, 0700)
	if v := detectVersion(game); v.Version != "" {
		t.Fatal(v)
	}
	os.WriteFile(filepath.Join(d, "steamapps", "appmanifest_7.acf"), []byte("\"AppState\"\n{\n\t\"installdir\"\t\t\"My Game\"\n\t\"buildid\"\t\t\"998877\"\n}"), 0600)
	if v := detectVersion(game); v.Version != "Steam build 998877" {
		t.Fatal(v)
	}
	os.WriteFile(filepath.Join(game, "version.txt"), []byte("Version: v1.4.2\n"), 0600)
	if v := detectVersion(game); v.Version != "1.4.2" || v.Conflict {
		t.Fatal(v)
	}
	os.WriteFile(filepath.Join(game, "manifest.json"), []byte(`{"version":"1.4.2.0"}`), 0600)
	if v := detectVersion(game); v.Conflict {
		t.Fatal("same version reported as a conflict", v)
	}
	os.WriteFile(filepath.Join(game, "package.json"), []byte(`{"version":"2.0.1"}`), 0600)
	if v := detectVersion(game); !v.Conflict || len(v.Found) != 2 {
		t.Fatal("conflict missed", v)
	}
	named := filepath.Join(d, "Mod_v0.9.3.zip")
	os.WriteFile(named, nil, 0600)
	if v := detectVersion(named); v.Version != "0.9.3" {
		t.Fatal(v)
	}
	if exe := os.Getenv("MAGIS_TEST_EXE"); exe != "" {
		if v := exeVersion(exe); v != "1.5.2.0" {
			t.Fatal("program version", v)
		}
	}
}
func resetQueue(t *testing.T) {
	queue.Lock()
	queue.Items, queue.Paused, queue.path, queue.jobs = nil, false, "", nil
	queue.Unlock()
}
func queueCall(action string, v url.Values) (int, string) {
	r := httptest.NewRequest("POST", "/", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	queueAction(w, r, action)
	return w.Code, w.Body.String()
}
func TestQueue(t *testing.T) {
	l := newLab(t, 2, 9)
	applySettings(netSettings{Version: 1})
	cfg := configDir(t)
	resetQueue(t)
	t.Cleanup(func() { resetQueue(t) })
	loadQueue()
	queueCall("queue-pause", nil)
	dirs := []string{t.TempDir(), t.TempDir(), t.TempDir()}
	for _, d := range dirs {
		if c, b := queueCall("queue-add", url.Values{"link": {l.link()}, "dst": {d}}); c != 200 {
			t.Fatal(b)
		}
	}
	if c, _ := queueCall("queue-add", url.Values{"link": {l.link()}, "dst": {dirs[0]}}); c != 400 {
		t.Fatal("duplicate accepted")
	}
	if c, _ := queueCall("queue-add", url.Values{"link": {"http://x/"}, "dst": {dirs[0]}}); c != 400 {
		t.Fatal("insecure link accepted")
	}
	raw, _ := os.ReadFile(filepath.Join(cfg, "MagisBridge", "queue.dat"))
	if len(raw) == 0 {
		t.Fatal("queue not saved")
	}
	order := func() (out []string) {
		_, b := queueCall("queue-get", nil)
		var q struct {
			Items []struct{ ID, Destination, Status string }
		}
		json.Unmarshal([]byte(b), &q)
		for _, x := range q.Items {
			out = append(out, x.ID)
		}
		if strings.Contains(b, l.key) {
			t.Fatal("link exposed in queue listing")
		}
		return
	}
	a := order()
	queueCall("queue-top", url.Values{"id": {a[2]}})
	queueCall("queue-down", url.Values{"id": {a[0]}})
	if b := order(); b[0] != a[2] || b[1] != a[1] || b[2] != a[0] {
		t.Fatal("priority order", a, b)
	}
	resetQueue(t)
	loadQueue()
	if len(order()) != 3 {
		t.Fatal("queue lost on restart")
	}
	os.WriteFile(filepath.Join(dirs[1], "game.bin"), []byte("in the way"), 0600)
	queueCall("queue-resume", nil)
	l.until("the queue to drain", func() bool {
		queue.Lock()
		defer queue.Unlock()
		n := map[string]int{}
		for _, x := range queue.Items {
			n[x.Status]++
		}
		return n[queueDone] == 2 && n[queueFailed] == 1
	})
	l.check(dirs[0])
	l.check(dirs[2])
	if b, _ := os.ReadFile(filepath.Join(dirs[1], "game.bin")); string(b) != "in the way" {
		t.Fatal("existing file replaced")
	}
}

// Resume reuses a scan when nothing changed, and never when something did.
func TestQuickResumeAndMove(t *testing.T) {
	configDir(t)
	oldDir, oldServer := checkpointDir, server
	checkpointDir = t.TempDir()
	defer func() { mu.Lock(); checkpointDir, server, network = oldDir, oldServer, State{}; mu.Unlock() }()
	parent := t.TempDir()
	root := filepath.Join(parent, "Game")
	os.MkdirAll(filepath.Join(root, "sub"), 0700)
	os.WriteFile(filepath.Join(root, "sub", "a.bin"), bytes.Repeat([]byte("abc"), 4<<20), 0600)
	os.WriteFile(filepath.Join(root, "b.txt"), []byte("text"), 0600)
	info, _ := os.Stat(root)
	v, e := prepareFolder(root, nil)
	if e != nil {
		t.Fatal(e)
	}
	hash := hexHash(nil)
	hash = strings.ToLower(hexOf(v))
	key := shortShareKey()
	p := savedShare{Key: key, Source: root, Hash: hash, Name: "Game", Virtual: true}
	saveScan(key, root, hash, info, v, nil)
	_, q, _, e := quickScan(p, nil)
	if e != nil {
		t.Fatal(e)
	}
	for i := range v.blocks {
		if a, e := v.readBlock(i); e != nil {
			t.Fatal(e)
		} else if b, e := q.readBlock(i); e != nil || !bytes.Equal(a, b) {
			t.Fatal("restored share differs", i, e)
		}
	}
	if len(q.files) != len(v.files) || q.files[1].Name != v.files[1].Name {
		t.Fatal("file list")
	}
	os.WriteFile(filepath.Join(root, "sub", "new.txt"), nil, 0600)
	if _, _, _, e = quickScan(p, nil); e == nil {
		t.Fatal("added file missed")
	}
	os.Remove(filepath.Join(root, "sub", "new.txt"))
	os.Chtimes(filepath.Join(root, "sub"), time.Now(), v.files[2].source.info.ModTime())
	// Moving: same content and name elsewhere is accepted, other data is not.
	mu.Lock()
	links[key] = &publication{savedShare: p}
	server = nil
	mu.Unlock()
	defer func() { mu.Lock(); removeLink(key); mu.Unlock() }()
	wait := func() {
		for {
			mu.Lock()
			busy := s.Busy
			mu.Unlock()
			if !busy {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	other := filepath.Join(t.TempDir(), "Game")
	os.MkdirAll(other, 0700)
	os.WriteFile(filepath.Join(other, "b.txt"), []byte("different"), 0600)
	mu.Lock()
	resumeLink(key, other, resumeQuick)
	mu.Unlock()
	wait()
	mu.Lock()
	if links[key].handler != nil || links[key].Source != root {
		t.Fatal("wrong folder accepted")
	}
	mu.Unlock()
	moved := filepath.Join(t.TempDir(), "Game")
	if e = os.Rename(root, moved); e != nil {
		t.Fatal(e)
	}
	mu.Lock()
	resumeLink(key, moved, resumeQuick)
	mu.Unlock()
	wait()
	mu.Lock()
	defer mu.Unlock()
	if links[key].handler == nil || links[key].Source != moved {
		t.Fatal("moved folder refused", s.Error)
	}
	if r := savedRecord(t, key); r.Source != moved {
		t.Fatal("new location not saved", r.Source)
	}
}

// Changed files are refused on a normal resume and accepted on request, with
// the link unchanged.
func TestUpdateShare(t *testing.T) {
	configDir(t)
	mu.Lock()
	oldDir, oldServer := checkpointDir, server
	checkpointDir, server = t.TempDir(), nil
	mu.Unlock()
	path := filepath.Join(t.TempDir(), "mod.bin")
	os.WriteFile(path, []byte("one"), 0600)
	key := shortShareKey()
	mu.Lock()
	links[key] = &publication{savedShare: savedShare{Key: key, Source: path, Name: "mod.bin", Hash: hexHash([]byte("one"))}}
	mu.Unlock()
	defer func() {
		mu.Lock()
		removeLink(key)
		checkpointDir, server, network = oldDir, oldServer, State{}
		mu.Unlock()
	}()
	run := func(mode int) bool {
		mu.Lock()
		resumeLink(key, "", mode)
		mu.Unlock()
		for {
			mu.Lock()
			if !s.Busy {
				defer mu.Unlock()
				s = State{}
				return links[key].handler != nil
			}
			mu.Unlock()
			time.Sleep(5 * time.Millisecond)
		}
	}
	os.WriteFile(path, []byte("two!"), 0600)
	if run(resumeQuick) || run(resumeDeep) {
		t.Fatal("changed file shared without approval")
	}
	if !run(resumeUpdate) {
		t.Fatal("update refused")
	}
	mu.Lock()
	hash := links[key].Hash
	saved := savedRecord(t, key)
	mu.Unlock()
	if hash != hexHash([]byte("two!")) || saved.Hash != hash {
		t.Fatal("new version not saved")
	}
}

// savedRecord reads a share record the way the app does. Windows encrypts it.
func savedRecord(t *testing.T, key string) (r savedShare) {
	t.Helper()
	b, e := os.ReadFile(filepath.Join(checkpointDir, key+".dat"))
	if e == nil {
		b, e = protect(b, false)
	}
	if e == nil {
		e = json.Unmarshal(b, &r)
	}
	if e != nil {
		t.Fatal(e)
	}
	return
}
func hexOf(v *virtualZip) string {
	const d = "0123456789abcdef"
	var out []byte
	for _, x := range v.whole.Sum(nil) {
		out = append(out, d[x>>4], d[x&15])
	}
	return string(out)
}

// Every direct packet is dropped, as behind two strict routers.
func TestHelperRelay(t *testing.T) {
	l := newLab(t, 5, 77)
	testAdapter = &linkNet{loss: 1, bytes: 1e9}
	oldAfter, oldSuffix := helperAfter, helperSuffix
	helperAfter, helperSuffix = 200*time.Millisecond, strings.TrimPrefix(l.srv.URL, "https://127.0.0")
	t.Cleanup(func() { helperAfter, helperSuffix = oldAfter, oldSuffix })
	mu.Lock()
	oldServer, oldNet := server, network
	server, network = l.srv.Config, State{Online: true, Link: l.srv.URL + "/"}
	mu.Unlock()
	t.Cleanup(func() { mu.Lock(); server, network = oldServer, oldNet; mu.Unlock() })
	applySettings(netSettings{Version: 1, Swarm: true})
	l.noData.Store(true)
	seed := l.node(&l.m, l.data, all)
	d := t.TempDir()
	swarmPatience = 1500 * time.Millisecond
	if nativeReceive(timeout(t, 60*time.Second), l.link(), d) == nil {
		t.Fatal("worked without the helper switch")
	}
	applySettings(netSettings{Version: 1, Swarm: true, Helper: true})
	swarmPatience = 15 * time.Second
	if e := nativeReceive(timeout(t, 60*time.Second), l.link(), d); e != nil {
		t.Fatal(e)
	}
	l.check(d)
	if seed.uploaded.Load() < int64(len(l.data)) || l.payload.Load() != 0 {
		t.Fatal("pieces did not come through the helper")
	}
}
func TestHelperAddress(t *testing.T) {
	for _, s := range []string{"https://a.tail1.ts.net/"} {
		if !validHelper(s) {
			t.Fatal("refused", s)
		}
	}
	for _, s := range []string{"http://a.ts.net/", "https://a.ts.net", "https://a.ts.net/x", "https://a.ts.net:8443/", "https://u@a.ts.net/", "https://a.ts.net.evil.com/", "https://127.0.0.1/", "https://.ts.net/", "https://evil.com/?.ts.net/", "https://evil.com#.ts.net/"} {
		if validHelper(s) {
			t.Error("accepted", s)
		}
	}
}
func TestFavoritesHideKeys(t *testing.T) {
	d := configDir(t)
	key := shortShareKey()
	links[key] = &publication{savedShare: savedShare{Key: key}}
	defer delete(links, key)
	p := defaultPreferences()
	p.Favorites = []string{key}
	b, _ := json.Marshal(p)
	w := httptest.NewRecorder()
	preferencesAction(w, httptest.NewRequest("POST", "/", bytes.NewReader(b)), "preferences-save")
	raw, _ := os.ReadFile(filepath.Join(d, "MagisBridge", "ui-preferences.json"))
	if w.Code != 204 || len(raw) == 0 || strings.Contains(string(raw), key) {
		t.Fatal("share key stored in plain text", w.Code)
	}
	w = httptest.NewRecorder()
	preferencesAction(w, httptest.NewRequest("POST", "/", nil), "preferences-get")
	if !strings.Contains(w.Body.String(), key) {
		t.Fatal("favorite lost")
	}
}

// Parsers that read other people's data must never crash or accept bad paths.
func FuzzHostileInput(f *testing.F) {
	f.Add([]byte(`{"Name":"a","Size":1,"Hash":"` + hexHash(nil) + `","Blocks":["` + hexHash(nil) + `"]}`))
	f.Add([]byte(`{"ID":"x","Rates":[{"ID":"y","Speed":-1}],"Signal":{"Kind":"offer"}}`))
	f.Add(makeZip(f, fakeEntry{"Game/a.txt", "hello", 0}))
	f.Add([]byte(`"installdir" "x"`))
	dir := f.TempDir()
	key, hash := "k", hexHash(nil)
	tr := newTracker(key, hash, "", 5)
	f.Fuzz(func(t *testing.T, b []byte) {
		var m nativeMeta
		if json.Unmarshal(b, &m) == nil && validManifest(&m) == nil {
			if !safeName(m.Name) || !filepath.IsLocal(m.Name) {
				t.Fatal("unsafe manifest name")
			}
			loadCheckpoint(filepath.Join(dir, "none"), m.Size, &m)
		}
		for _, a := range []string{"announce", "signal", "poll-x"} {
			r := httptest.NewRequest("POST", "/", bytes.NewReader(b))
			r.Header.Set("X-Magis-Direct", "1")
			tr.serve(httptest.NewRecorder(), r, a)
		}
		r := httptest.NewRequest("POST", "/", bytes.NewReader(b))
		r.Header.Set("X-Magis-Direct", "1")
		serveHelper(httptest.NewRecorder(), r, key)
		var h handshake
		json.Unmarshal(b, &h)
		readManifest(b, b, "v1.0.0")
		linkBackups(string(b))
		nativeURL("https://a.b.ts.net/k/#" + string(b))
		if list, ok := parseChunks(b, int64(len(b))); ok {
			for _, c := range list {
				if c.off+int64(c.size) > int64(len(b)) {
					t.Fatal("chunk outside file")
				}
			}
		}
		findVersion(string(b))
		box, e := os.MkdirTemp(dir, "x")
		if e != nil {
			t.Fatal(e)
		}
		defer os.RemoveAll(box)
		for _, n := range []string{"a.zip", "a.tar.zst"} {
			p := filepath.Join(box, "in", n)
			os.MkdirAll(filepath.Dir(p), 0700)
			os.WriteFile(p, b, 0600)
			extractArchive(context.Background(), p, nil)
		}
		if list, _ := os.ReadDir(box); len(list) != 1 {
			t.Fatal("extraction escaped its folder")
		}
	})
}

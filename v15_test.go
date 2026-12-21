package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// protectLab puts a password on the lab's share.
func (l *swarmLab) protectLab(password string, expires int64) {
	auth, e := passwordAuth(l.key, password)
	if e != nil {
		l.t.Fatal(e)
	}
	info, _ := os.Stat(l.path)
	rec := savedShare{Key: l.key, Name: "game.bin", Hash: l.m.Hash, Auth: auth, Expires: expires}
	mu.Lock()
	defer mu.Unlock()
	blockHashes = l.m.Blocks
	links[l.key] = &publication{savedShare: rec, handler: download(l.path, rec, info), activity: &activity{}, track: newTracker(l.key, l.m.Hash, auth, len(l.m.Blocks))}
	blockHashes = nil
	guesses.Lock()
	clear(guesses.from)
	guesses.Unlock()
	linkAuths.Delete(l.key)
	l.t.Cleanup(func() { linkAuths.Delete(l.key) })
}

func TestPasswordLink(t *testing.T) {
	l := newLab(t, 3, 100)
	l.protectLab("correct horse", 0)
	dir := t.TempDir()
	if e := nativeReceive(timeout(t, 20*time.Second), l.link(), dir); e != errPassword {
		t.Fatal("no password was accepted:", e)
	}
	// Every address on the link is closed, not only the first page.
	for _, p := range []string{"native-meta", "data", "blocks", "layout", "more", "progress", "swarm/announce", "quic", "rtc", "ping", "list", "chunks/0"} {
		if p == "quic" || p == "rtc" {
			w := httptest.NewRecorder()
			routeShare(w, httptest.NewRequest("POST", "/"+l.key+"/"+p, nil))
			if w.Code != 401 {
				t.Fatal(p, w.Code)
			}
			continue
		}
		res, e := l.srv.Client().Get(l.link() + p)
		if e != nil {
			t.Fatal(e)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatal(p, res.StatusCode)
		}
	}
	if e := enterPassword(l.link(), "wrong horse"); e != nil {
		t.Fatal(e)
	}
	if e := nativeReceive(timeout(t, 20*time.Second), l.link(), dir); e != errPassword {
		t.Fatal("wrong password was accepted:", e)
	}
	enterPassword(l.link(), "correct horse")
	if e := nativeReceive(timeout(t, 60*time.Second), l.link(), dir); e != nil {
		t.Fatal(e)
	}
	l.check(dir)
	// A proof made for another host is useless here.
	r := httptest.NewRequest("GET", "/"+l.key+"/native-meta", nil)
	r.Header.Set("X-Magis-Auth", proof(linkAuth(l.key), "auth", "elsewhere.ts.net"))
	w := httptest.NewRecorder()
	if routeShare(w, r); w.Code != 401 {
		t.Fatal("proof for another host accepted", w.Code)
	}
}

func TestPasswordPage(t *testing.T) {
	l := newLab(t, 1, 0)
	l.protectLab("correct horse", 0)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Transport: http.DefaultTransport, Jar: jar}
	get := func() (int, string) {
		res, e := c.Get(l.link())
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := get(); code != 401 || !strings.Contains(body, "Password needed") || strings.Contains(body, "game.bin") {
		t.Fatal("page leaks or is missing", code)
	}
	res, e := c.PostForm(l.link(), url.Values{"password": {"correct horse"}})
	if e != nil {
		t.Fatal(e)
	}
	res.Body.Close()
	if code, body := get(); code != 200 || !strings.Contains(body, "game.bin") {
		t.Fatal("the right password did not open the page", code)
	}
	other := &http.Client{Transport: http.DefaultTransport}
	codes := 0
	for range freeGuesses + 2 {
		res, e := other.PostForm(l.link(), url.Values{"password": {"guess guess"}})
		if e != nil {
			t.Fatal(e)
		}
		res.Body.Close()
		if res.StatusCode == 429 {
			codes++
		}
	}
	if codes != 2 {
		t.Fatal("guessing is not limited", codes)
	}
}

func TestExpiry(t *testing.T) {
	configDir(t)
	l := newLab(t, 2, 0)
	l.protectLab("", time.Now().Add(2*time.Second).Unix())
	n := l.node(&nativeMeta{Name: l.m.Name, Size: l.m.Size, Hash: l.m.Hash, Blocks: l.m.Blocks, Expires: time.Now().Add(2 * time.Second).Unix()}, l.data, all)
	l.until("the swarm to end", func() bool { return n.state.Load() == ownerRevoked })
	if e := nativeReceive(timeout(t, 20*time.Second), l.link(), t.TempDir()); e == nil || !strings.Contains(e.Error(), "expired") {
		t.Fatal("expired link still works:", e)
	}
	stopExpired()
	mu.Lock()
	running := links[l.key].handler != nil
	mu.Unlock()
	if running {
		t.Fatal("still running")
	}
}

func TestParallelQueue(t *testing.T) {
	configDir(t)
	a := newLab(t, 3, 11)
	b := newLab(t, 3, 12)
	applySettings(netSettings{Version: 1, Parallel: 2, SkipExtras: true})
	a.lim.SetLimit(16 << 20)
	b.lim.SetLimit(16 << 20)
	http.DefaultTransport = splitTransport{a, b}
	resetQueue(t)
	da, db := t.TempDir(), t.TempDir()
	queue.Lock()
	if e := addToQueue(queueItem{Link: a.link(), Destination: da, Priority: -1}); e != nil {
		t.Fatal(e)
	}
	if e := addToQueue(queueItem{Link: b.link(), Destination: db, Priority: 1}); e != nil {
		t.Fatal(e)
	}
	if addToQueue(queueItem{Link: b.link(), Destination: db}) == nil {
		t.Fatal("duplicate accepted")
	}
	queue.Unlock()
	runQueue()
	together := false
	a.until("both to finish", func() bool {
		together = together || len(activeJobs()) == 2
		queue.Lock()
		defer queue.Unlock()
		for _, x := range queue.Items {
			if x.Status == queueFailed {
				t.Fatal(x.Error)
			}
			if x.Status != queueDone {
				return false
			}
		}
		return true
	})
	if !together {
		t.Fatal("downloads did not run together")
	}
	a.check(da)
	b.check(db)
}

type splitTransport struct{ a, b *swarmLab }

func (s splitTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if "https://"+r.URL.Host == s.a.srv.URL {
		return s.a.srv.Client().Transport.RoundTrip(r)
	}
	return s.b.srv.Client().Transport.RoundTrip(r)
}

func TestJobBalance(t *testing.T) {
	high, low := &downloadJob{}, &downloadJob{}
	high.priority.Store(1)
	low.priority.Store(-1)
	jobs.Lock()
	jobs.active = map[*downloadJob]bool{high: true, low: true}
	jobs.Unlock()
	defer func() { jobs.Lock(); jobs.active = nil; jobs.Unlock() }()
	var b jobBalance
	b.step()
	time.Sleep(250 * time.Millisecond)
	high.wire.Add(5 << 20)
	low.wire.Add(5 << 20)
	b.step()
	if high.pace != nil || low.pace == nil {
		t.Fatal("priority not applied")
	}
	// When the important download stalls, the other one may use everything.
	time.Sleep(250 * time.Millisecond)
	low.wire.Add(1 << 20)
	b.step()
	if low.pace != nil {
		t.Fatal("bandwidth wasted while the important download waits")
	}
}

func TestLiveAdditions(t *testing.T) {
	configDir(t)
	l := newLab(t, 2, 5)
	resetQueue(t)
	extra := filepath.Join(t.TempDir(), "patch.bin")
	os.WriteFile(extra, bytes.Repeat([]byte("patch "), 5000), 0600)
	add := func(parent, path string) (string, error) {
		info, _ := os.Stat(path)
		hash, e := digest(path, make(chan struct{}))
		if e != nil {
			t.Fatal(e)
		}
		mu.Lock()
		defer mu.Unlock()
		old := checkpointDir
		checkpointDir = t.TempDir()
		defer func() { checkpointDir = old }()
		server = &http.Server{} // no tunnel in this test
		defer func() { server = nil }()
		ready, currentZip = info, nil
		s = State{Path: path, Hash: hash}
		options = shareOptions{Parent: parent}
		e = publish("")
		s, ready, options = State{}, nil, shareOptions{}
		if e != nil {
			return "", e
		}
		kids := childrenOf(parent)
		return kids[len(kids)-1], nil
	}
	kid, e := add(l.key, extra)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := add(l.key, extra); e == nil {
		t.Fatal("same name accepted twice")
	}
	if _, e := add(kid, l.path); e == nil {
		t.Fatal("an addition cannot have additions")
	}
	dir := t.TempDir()
	if e := nativeReceive(timeout(t, 60*time.Second), l.link(), dir); e != nil {
		t.Fatal(e)
	}
	l.check(dir)
	runQueue()
	l.until("the added file", func() bool { b, _ := os.ReadFile(filepath.Join(dir, "patch.bin")); return len(b) == 30000 })
	mu.Lock()
	pauseLink(l.key)
	stopped := links[kid].handler == nil
	removeLink(l.key)
	gone := links[kid] == nil
	mu.Unlock()
	if !stopped || !gone {
		t.Fatal("additions outlive their link")
	}
}

func resetIdentity(t *testing.T) {
	configDir(t)
	ident.Lock()
	ident.loaded, ident.dir, ident.Name, ident.key = false, t.TempDir(), "", nil
	ident.Unlock()
	t.Cleanup(func() {
		ident.Lock()
		ident.loaded, ident.dir, ident.Name, ident.key, ident.people = false, "", "", nil, nil
		ident.Unlock()
	})
}
func call(f func(http.ResponseWriter, *http.Request, string) bool, action string, v url.Values, out any) (int, string) {
	r := httptest.NewRequest("POST", "/", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	f(w, r, action)
	if out != nil {
		json.Unmarshal(w.Body.Bytes(), out)
	}
	return w.Code, w.Body.String()
}

type identityReply struct {
	Name, Key, Fingerprint, Backup string
	People                         []struct{ Key, Trust string }
}

func TestIdentity(t *testing.T) {
	resetIdentity(t)
	var me identityReply
	if code, b := call(identityAction, "identity-save", url.Values{"name": {"Ann\u202e Example"}}, &me); code != 200 || me.Name != "Ann Example" || len(me.Fingerprint) != 19 {
		t.Fatal(code, b)
	}
	first := me.Key
	call(identityAction, "identity-export", url.Values{"password": {"backup pass"}}, &me)
	backup := me.Backup
	if backup == "" || strings.Contains(backup, "Ann") {
		t.Fatal("no backup")
	}
	l := newLab(t, 2, 0)
	dir := t.TempDir()
	if e := nativeReceive(timeout(t, 40*time.Second), l.link(), dir); e != nil {
		t.Fatal(e)
	}
	if nativeJob.state().OwnerKey != first {
		t.Fatal("sender not shown")
	}
	call(identityAction, "trust", url.Values{"key": {first}, "trust": {blocked}}, nil)
	if e := nativeReceive(timeout(t, 40*time.Second), l.link(), t.TempDir()); e == nil || !strings.Contains(e.Error(), "blocked") {
		t.Fatal("blocked sender accepted", e)
	}
	call(identityAction, "trust", url.Values{"key": {first}, "trust": {""}}, nil)
	// A signature cannot be moved to another link or another file.
	m := l.m
	m.Owner = signOwner(l.key, &m)
	if _, e := checkOwner(l.key, &m); e != nil {
		t.Fatal(e)
	}
	if _, e := checkOwner(shortShareKey(), &m); e == nil {
		t.Fatal("signature accepted on another link")
	}
	m.Hash = strings.Repeat("0", 64)
	if _, e := checkOwner(l.key, &m); e == nil {
		t.Fatal("signature accepted on another file")
	}
	call(identityAction, "identity-remove", nil, &me)
	if me.Key != "" {
		t.Fatal("not removed")
	}
	if code, _ := call(identityAction, "identity-import", url.Values{"backup": {backup}, "password": {"wrong pass"}}, nil); code != 400 {
		t.Fatal("wrong backup password accepted")
	}
	if call(identityAction, "identity-import", url.Values{"backup": {backup}, "password": {"backup pass"}}, &me); me.Key != first {
		t.Fatal("backup did not restore the identity")
	}
}

func TestReservedNames(t *testing.T) {
	old := officialKeys
	defer func() { officialKeys = old }()
	if reserved("MagisMods", "x") {
		t.Fatal("enforced without an official key")
	}
	officialKeys = strings.Repeat("ab", 32)
	for _, n := range []string{"MagisMods", "Mag1s M0ds", "magis-mods", "Маgis Mods", "M a g i s"} {
		if !reserved(n, strings.Repeat("cd", 32)) {
			t.Fatal(n)
		}
		if reserved(n, officialKeys) {
			t.Fatal("official identity refused")
		}
	}
	if reserved("Magnus", "x") {
		t.Fatal("ordinary name refused")
	}
}

func TestDirectory(t *testing.T) {
	resetIdentity(t)
	oldWork, oldSuffix, oldSettings := listingWork, helperSuffix, currentSettings()
	listingWork = 4
	reset := func() {
		directory.Lock()
		directory.loaded, directory.dir = false, t.TempDir()
		directory.Unlock()
	}
	reset()
	applySettings(netSettings{Version: 1, Public: true})
	t.Cleanup(func() {
		listingWork, helperSuffix = oldWork, oldSuffix
		applySettings(oldSettings)
		directory.loaded = false
		directory.dir = ""
	})
	var me identityReply
	call(identityAction, "identity-save", url.Values{"name": {"Ann"}}, &me)
	now := time.Now()
	make := func(n int, f func(*listing)) listing {
		x := listing{Link: fmt.Sprintf("https://pc.tail1.ts.net/%s/", shortShareKey()), Hash: strings.Repeat("ab", 32), Name: fmt.Sprintf("Mod %d.zip", n), About: "A test", Kind: "Mods", Size: 5, Owner: me.Key, OwnerName: "Ann", Seq: now.Unix(), Expires: now.Add(time.Hour).Unix()}
		if f != nil {
			f(&x)
		}
		x.sign(ident.key)
		return x
	}
	bad := map[string]func(*listing){
		"other host":  func(x *listing) { x.Link = "https://example.com/" + shortShareKey() + "/" },
		"local host":  func(x *listing) { x.Link = "https://127.0.0.1/" + shortShareKey() + "/" },
		"fragment":    func(x *listing) { x.Link += "#x" },
		"too long":    func(x *listing) { x.Expires = now.Add(30 * 24 * time.Hour).Unix() },
		"past":        func(x *listing) { x.Expires = now.Unix() - 1 },
		"future":      func(x *listing) { x.Seq = now.Add(time.Hour).Unix() },
		"bad name":    func(x *listing) { x.Name = "../x" },
		"bidi":        func(x *listing) { x.About = "abc\u202ezip" },
		"kind":        func(x *listing) { x.Kind = "Else" },
		"other owner": func(x *listing) { x.Owner = strings.Repeat("ab", 32) },
	}
	for name, f := range bad {
		if x := make(0, f); x.valid(now) {
			t.Fatal("accepted:", name)
		}
	}
	good := make(1, func(x *listing) { x.Name = "Unique.zip" })
	changed := good
	changed.About = "Changed"
	if !good.valid(now) || changed.valid(now) {
		t.Fatal("signature check")
	}
	post := func(from string, list ...listing) int {
		b, _ := json.Marshal(exchange{Listings: list})
		r := httptest.NewRequest("POST", "/directory", bytes.NewReader(b))
		r.Header.Set("X-Magis-Direct", "1")
		r.RemoteAddr = from + ":1"
		w := httptest.NewRecorder()
		routeShare(w, r)
		return w.Code
	}
	if c := post("10.0.0.1", good, changed); c != 204 {
		t.Fatal(c)
	}
	if c := post("10.0.0.1", good); c != 429 {
		t.Fatal("no rate limit", c)
	}
	var many []listing
	for i := range maxPerHost + 10 {
		many = append(many, make(i+10, nil))
	}
	post("10.0.0.2", many...)
	type reply struct {
		Total int
		Items []struct{ ID, Name, Trust string }
	}
	var out reply
	if call(directoryAction, "directory-get", nil, &out); out.Total != maxPerHost {
		t.Fatal("one address filled the list", out.Total)
	}
	out = reply{}
	if call(directoryAction, "directory-get", url.Values{"q": {"unique ann"}}, &out); out.Total != 1 {
		t.Fatal("search", out)
	}
	id := out.Items[0].ID
	gone := good
	gone.Removed, gone.Seq = true, good.Seq+5
	gone.sign(ident.key)
	post("10.0.0.3", gone)
	post("10.0.0.4", good) // an old copy must not bring it back
	out = reply{}
	if call(directoryAction, "directory-get", url.Values{"q": {"unique ann"}}, &out); out.Total != 0 {
		t.Fatal("withdrawn listing is back")
	}
	_ = id
	call(identityAction, "trust", url.Values{"key": {me.Key}, "trust": {blocked}}, nil)
	out = reply{}
	if call(directoryAction, "directory-get", nil, &out); out.Total != 0 {
		t.Fatal("blocked sender shown")
	}
	applySettings(netSettings{Version: 1})
	if c := post("10.0.0.5", good); c != 404 {
		t.Fatal("answers while turned off", c)
	}
}

// A listing travels from one app to another and opens only if it is genuine.
func TestDirectoryExchange(t *testing.T) {
	resetIdentity(t)
	var me identityReply
	call(identityAction, "identity-save", url.Values{"name": {"Ann"}}, &me)
	l := newLab(t, 1, 0)
	base, _ := url.Parse(l.srv.URL)
	oldWork, oldSuffix := listingWork, helperSuffix
	listingWork, helperSuffix = 4, ":"+base.Port()
	t.Cleanup(func() { listingWork, helperSuffix = oldWork, oldSuffix; directory.loaded = false; directory.dir = "" })
	directory.Lock()
	directory.loaded, directory.dir = false, t.TempDir()
	directory.Unlock()
	applySettings(netSettings{Version: 1, Public: true})
	mu.Lock()
	network = State{Online: true, Link: l.srv.URL + "/"}
	mu.Unlock()
	defer func() { mu.Lock(); network = State{}; mu.Unlock() }()
	directory.Lock()
	loadDirectory()
	directory.mine[l.key] = ownListing{"Test", "Mods"}
	directory.Unlock()
	if own := refreshOwn(); len(own) != 1 || own[0].Removed {
		t.Fatal("not listed", own)
	}
	w := httptest.NewRecorder()
	routeShare(w, httptest.NewRequest("GET", "/directory", nil))
	var x exchange
	if json.Unmarshal(w.Body.Bytes(), &x) != nil || len(x.Listings) != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e := checkListing(context.Background(), x.Listings[0]); e != nil {
		t.Fatal(e)
	}
	fake := x.Listings[0]
	fake.Hash = strings.Repeat("00", 32)
	if checkListing(context.Background(), fake) == nil {
		t.Fatal("mismatched listing opened")
	}
	mu.Lock()
	links[l.key].Auth = strings.Repeat("ab", 32)
	mu.Unlock()
	if own := refreshOwn(); len(own) != 1 || !own[0].Removed {
		t.Fatal("a protected link stayed public")
	}
}

// A renamed file in the old copy, and an older download with another version
// number, are both used instead of downloading everything again.
func TestDeltaRenamed(t *testing.T) {
	l := newLab(t, 3, 0) // 24 MB
	applySettings(netSettings{Version: 1})
	for name, place := range map[string]func(string) (dst string, reuse []string){
		"renamed in the game folder": func(d string) (string, []string) {
			mine := filepath.Join(d, "Old", "data")
			os.MkdirAll(mine, 0700)
			os.WriteFile(filepath.Join(mine, "renamed.bin"), l.data, 0600)
			return filepath.Join(d, "out"), []string{filepath.Join(d, "Old")}
		},
		"older download": func(d string) (string, []string) {
			old := append([]byte("a changed start"), l.data[1000:]...)
			os.MkdirAll(filepath.Join(d, "out"), 0700)
			os.WriteFile(filepath.Join(d, "out", "game_v1.2.bin"), old, 0600)
			return filepath.Join(d, "out"), nil
		},
	} {
		l.payload.Store(0)
		dst, reuse := place(t.TempDir())
		os.MkdirAll(dst, 0700)
		if e := nativeReceive(timeout(t, 60*time.Second), l.link(), dst, reuse...); e != nil {
			t.Fatal(name, e)
		}
		l.check(dst)
		part := float64(l.payload.Load()) / float64(len(l.data))
		t.Logf("%s: downloaded %.1f%%", name, part*100)
		if part > .2 {
			t.Fatal(name, "was not reused")
		}
	}
	for _, x := range [][2]string{{"Mod_v1.2.zip", "Mod-1.10.zip"}, {"My Mod 3.pak", "my_mod_v4.pak"}} {
		if !sameStem(x[0], x[1]) {
			t.Fatal(x)
		}
	}
	for _, x := range [][2]string{{"Mod A.zip", "Mod B.zip"}, {"a1.zip", "a1.7z"}, {"1.zip", "2.zip"}} {
		if sameStem(x[0], x[1]) {
			t.Fatal(x)
		}
	}
}

// Bookkeeping for a 250 GB share must stay cheap.
func TestScale250GB(t *testing.T) {
	const size = 250 << 30
	m := &nativeMeta{Name: "big.bin", Size: size, Hash: strings.Repeat("ab", 32)}
	for i := range size / chunkSize {
		m.Blocks = append(m.Blocks, hexHash([]byte(fmt.Sprint(i))))
	}
	if e := validManifest(m); e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(m)
	s := newStore(m, func(int, []byte) error { return nil })
	path := filepath.Join(t.TempDir(), "x.partial")
	f, _ := os.Create(path)
	defer f.Close()
	at := time.Now()
	for i := range m.Blocks {
		s.set(i, true)
		if i%100 == 0 {
			if e := saveCheckpoint(path, f, s); e != nil {
				t.Fatal(e)
			}
		}
	}
	t.Logf("%d pieces, manifest %.1f MB, marking all with %d saves %v", len(m.Blocks), float64(len(b))/1e6, len(m.Blocks)/100, time.Since(at).Round(time.Millisecond))
	if len(b) > 8<<20 {
		t.Fatal("manifest is too large")
	}
}

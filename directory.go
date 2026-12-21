package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/bits"
	mrand "math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Public discovery is off by default. A listing is a signed note saying "this
// person shares this file at this link". Apps that take part pass the notes on
// to each other over their own sharing addresses, so no central server exists.
// Only links that their sender explicitly listed are ever sent.
type listing struct {
	Link, Hash, Name, About, Kind, Version string
	Size                                   int64
	Owner, OwnerName                       string
	Seq, Expires                           int64
	Removed                                bool
	Work                                   uint64
	Sig                                    string
}

// notice hides a listing for everyone. Only official identities can make one.
type notice struct {
	ID       string
	At       int64
	Key, Sig string
}
type exchange struct {
	Listings []listing
	Notices  []notice
}

const (
	maxListings     = 4000
	maxPerHost      = 40
	maxNotices      = 2000
	maxHosts        = 300
	listingLife     = 3 * 24 * time.Hour
	maxLife         = 7 * 24 * time.Hour
	exchangeLimit   = 4 << 20
	exchangeEntries = 1500
)

var listingWork = 18 // leading zero bits; makes mass posting costly
var listingKinds = []string{"Mods", "Games", "Software", "Video", "Music", "Documents", "Other"}

//go:embed directory-hosts.txt
var firstHosts string

type ownListing struct{ About, Kind string }

var directory struct {
	sync.Mutex
	loaded  bool
	dir     string
	all     map[string]listing
	notices map[string]notice
	hidden  map[string]bool
	mine    map[string]ownListing // share key to what the user agreed to publish
	hosts   map[string]int64      // last success
	posts   map[string]time.Time
	status  string
}

type savedDirectory struct {
	Listings []listing
	Notices  []notice
	Hidden   []string
	Mine     map[string]ownListing
	Hosts    map[string]int64
}

// loadDirectory is called with directory locked.
func loadDirectory() {
	d := &directory
	if d.loaded {
		return
	}
	d.loaded = true
	d.all, d.notices, d.hidden, d.mine, d.hosts, d.posts = map[string]listing{}, map[string]notice{}, map[string]bool{}, map[string]ownListing{}, map[string]int64{}, map[string]time.Time{}
	for _, x := range strings.Fields(strings.Join(slices.DeleteFunc(strings.Split(firstHosts, "\n"), func(s string) bool { return strings.HasPrefix(s, "#") }), "\n")) {
		if validHelper("https://" + x + "/") {
			d.hosts[x] = 0
		}
	}
	if d.dir == "" {
		base, e := os.UserConfigDir()
		if e != nil {
			return
		}
		d.dir = filepath.Join(base, "MagisBridge")
	}
	b := smallFile(filepath.Join(d.dir, "directory.dat"), 16<<20)
	if b == nil {
		return
	}
	b, e := protect(b, false)
	var s savedDirectory
	if e != nil || json.Unmarshal(b, &s) != nil {
		return
	}
	for _, n := range s.Notices {
		addNotice(n)
	}
	for _, x := range s.Listings {
		addListing(x)
	}
	for _, x := range s.Hidden {
		d.hidden[x] = true
	}
	for k, v := range s.Mine {
		if validShareKey(k) {
			d.mine[k] = v
		}
	}
	for h, at := range s.Hosts {
		if validHelper("https://"+h+"/") && len(d.hosts) < maxHosts {
			d.hosts[h] = at
		}
	}
}
func saveDirectory() error {
	d := &directory
	s := savedDirectory{Mine: d.mine, Hosts: d.hosts}
	for _, x := range d.all {
		s.Listings = append(s.Listings, x)
	}
	for _, x := range d.notices {
		s.Notices = append(s.Notices, x)
	}
	for x := range d.hidden {
		s.Hidden = append(s.Hidden, x)
	}
	b, _ := json.Marshal(s)
	b, e := protect(b, true)
	if e != nil {
		return e
	}
	return writeAtomic(filepath.Join(d.dir, "directory.dat"), b)
}

func (l *listing) id() string {
	h := sha256.Sum256([]byte("magis-listing-1\n" + l.Owner + "\n" + l.Link))
	return hex.EncodeToString(h[:16])
}
func (l *listing) host() string {
	u, e := url.Parse(l.Link)
	if e != nil {
		return ""
	}
	return u.Host
}
func (l *listing) text() []byte {
	c := *l
	c.Sig, c.Work = "", 0
	b, _ := json.Marshal(c)
	return append([]byte("magis-listing-1\n"), b...)
}
func workBits(text []byte, n uint64) int {
	h := sha256.Sum256(text)
	h = sha256.Sum256(binary.BigEndian.AppendUint64(h[:], n))
	return bits.LeadingZeros64(binary.BigEndian.Uint64(h[:]))
}
func plainText(s string, limit int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= limit && strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) < 0
}

// valid checks everything a listing claims about itself. Whether the link
// really serves that file from that sender is checked when it is opened.
func (l *listing) valid(now time.Time) bool {
	u, e := nativeURL(l.Link)
	if e != nil || u.String() != l.Link || !validHelper("https://"+u.Host+"/") || !validShareKey(shareKey(u)) || u.Path != "/"+shareKey(u)+"/" {
		return false
	}
	if h, e := hex.DecodeString(l.Hash); e != nil || len(h) != 32 || l.Size < 0 || l.Size > 1<<40 {
		return false
	}
	if !safeName(l.Name) || !plainText(l.Name, 160) || !plainText(l.About, 280) || !plainText(l.Version, 64) || !slices.Contains(listingKinds, l.Kind) {
		return false
	}
	if l.Expires <= now.Unix() || l.Expires > now.Add(maxLife).Unix() || l.Seq > now.Add(10*time.Minute).Unix() || l.Seq < 0 {
		return false
	}
	if !validKey(l.Owner) || l.OwnerName == "" || cleanName(l.OwnerName) != l.OwnerName || reserved(l.OwnerName, l.Owner) {
		return false
	}
	text := l.text()
	return workBits(text, l.Work) >= listingWork && verifyKey(l.Owner, l.Sig, text)
}
func (l *listing) sign(key ed25519.PrivateKey) {
	text := l.text()
	for l.Work = 0; workBits(text, l.Work) < listingWork; l.Work++ {
	}
	l.Sig = base64.StdEncoding.EncodeToString(ed25519.Sign(key, text))
}

// addListing accepts a new or newer listing.
func addListing(x listing) bool {
	d := &directory
	id := x.id()
	old, known := d.all[id]
	if known && old.Seq >= x.Seq {
		return false
	}
	if !x.valid(time.Now()) || trustOf(x.Owner) == blocked || d.notices[id].ID != "" {
		return false
	}
	if !known {
		n := 0
		for _, y := range d.all {
			if y.host() == x.host() {
				n++
			}
		}
		if n >= maxPerHost || len(d.all) >= maxListings {
			return false
		}
	}
	d.all[id] = x
	return true
}
func noticeText(n notice) []byte {
	return []byte(fmt.Sprintf("magis-notice-1\n%s\n%d", n.ID, n.At))
}
func addNotice(n notice) bool {
	d := &directory
	if d.notices[n.ID].ID != "" || len(d.notices) >= maxNotices || len(n.ID) != 32 || !isOfficial(n.Key) || !verifyKey(n.Key, n.Sig, noticeText(n)) {
		return false
	}
	d.notices[n.ID] = n
	delete(d.all, n.ID)
	return true
}
func pruneDirectory() {
	now := time.Now().Unix()
	for id, x := range directory.all {
		if x.Expires <= now {
			delete(directory.all, id)
		}
	}
	for at, t := range directory.posts {
		if time.Since(t) > time.Minute {
			delete(directory.posts, at)
		}
	}
}

// learnHost remembers an address that may take part.
func learnHost(host string) {
	if !validHelper("https://" + host + "/") {
		return
	}
	directory.Lock()
	defer directory.Unlock()
	loadDirectory()
	if _, ok := directory.hosts[host]; !ok && len(directory.hosts) < maxHosts {
		directory.hosts[host] = 0
	}
}
func bundle() exchange {
	var out exchange
	for _, x := range directory.all {
		if len(out.Listings) >= exchangeEntries { // map order is random, so each answer differs
			break
		}
		out.Listings = append(out.Listings, x)
	}
	for _, n := range directory.notices {
		out.Notices = append(out.Notices, n)
	}
	return out
}
func merge(x exchange) (added int) {
	for _, n := range x.Notices[:min(len(x.Notices), maxNotices)] {
		addNotice(n)
	}
	for _, l := range x.Listings[:min(len(x.Listings), exchangeEntries)] {
		if addListing(l) {
			added++
			if h := l.host(); len(directory.hosts) < maxHosts {
				if _, ok := directory.hosts[h]; !ok {
					directory.hosts[h] = 0
				}
			}
		}
	}
	return
}

// serveDirectory answers other apps. It exists only while the user takes part.
func serveDirectory(w http.ResponseWriter, r *http.Request) {
	if !currentSettings().Public {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	directory.Lock()
	defer directory.Unlock()
	loadDirectory()
	pruneDirectory()
	kind := r.Method + " " + remoteOf(r)
	if _, soon := directory.posts[kind]; soon || len(directory.posts) > 5000 {
		http.Error(w, "Slow down", 429)
		return
	}
	directory.posts[kind] = time.Now()
	switch r.Method {
	case "GET":
		b, _ := json.Marshal(bundle())
		w.Header().Set("Content-Type", "application/json")
		directory.Unlock()
		w.Write(b)
		directory.Lock()
	case "POST":
		directory.Unlock()
		b, e := readAllLimit(r.Body, 256<<10)
		var x exchange
		ok := e == nil && r.Header.Get("X-Magis-Direct") == "1" && json.Unmarshal(b, &x) == nil && len(x.Listings) <= 200
		directory.Lock()
		if !ok {
			http.Error(w, "Invalid listings", 400)
			return
		}
		merge(x)
		w.WriteHeader(204)
	default:
		http.Error(w, "Method", 405)
	}
}

// refreshOwn signs listings again while their links run, and withdraws those
// that stopped. It returns what other apps should hear about.
func refreshOwn() (out []listing) {
	mu.Lock()
	base := network.Link
	online := network.Online && validHelper(base)
	live := map[string]listing{}
	for key, p := range links {
		if p.handler != nil && p.Auth == "" && p.Parent == "" && !expired(p.Expires) {
			name := p.Name
			if p.Virtual {
				name += ".zip"
			}
			live[key] = listing{Link: base + key + "/", Hash: p.Hash, Name: name, Version: p.Version, Size: p.size}
		}
	}
	mu.Unlock()
	ident.Lock()
	loadIdentity()
	name, key := ident.Name, ident.key
	ident.Unlock()
	directory.Lock()
	defer directory.Unlock()
	loadDirectory()
	if key == nil {
		return nil
	}
	own := hex.EncodeToString(key.Public().(ed25519.PublicKey))
	now := time.Now()
	current := map[string]bool{}
	if online {
		for k, about := range directory.mine {
			x, ok := live[k]
			if !ok {
				continue
			}
			x.About, x.Kind, x.Owner, x.OwnerName = about.About, about.Kind, own, name
			x.Expires = now.Add(listingLife).Unix()
			current[x.id()] = true
			old, known := directory.all[x.id()]
			if known && !old.Removed && old.Hash == x.Hash && old.About == x.About && old.Kind == x.Kind && old.OwnerName == x.OwnerName && old.Expires-now.Unix() > int64(listingLife/time.Second)*2/3 {
				out = append(out, old)
				continue
			}
			x.Seq = max(now.Unix(), old.Seq+1)
			x.sign(key)
			if addListing(x) {
				out = append(out, x)
			}
		}
	}
	for id, x := range directory.all {
		if x.Owner == own && !current[id] && (online || directory.mine[keyOf(x.Link)] == ownListing{}) {
			if !x.Removed {
				x.Removed, x.Seq, x.Expires, x.About = true, max(now.Unix(), x.Seq+1), now.Add(listingLife).Unix(), ""
				x.sign(key)
				directory.all[id] = x
			}
			out = append(out, x)
		}
	}
	return
}
func keyOf(link string) string {
	u, e := url.Parse(link)
	if e != nil {
		return ""
	}
	return shareKey(u)
}

var directoryWake = make(chan struct{}, 1)

func pokeDirectory() {
	select {
	case directoryWake <- struct{}{}:
	default:
	}
}
func runDirectory(ctx context.Context) {
	for {
		wait := time.Minute
		if currentSettings().Public {
			if syncDirectory(ctx) > 0 {
				wait = 10 * time.Minute
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-directoryWake:
		case <-time.After(wait):
		}
	}
}

// syncDirectory asks a few apps for their listings and gives them ours.
func syncDirectory(ctx context.Context) (reached int) {
	own := refreshOwn()
	self := strings.TrimSuffix(strings.TrimPrefix(helperHost(), "https://"), "/")
	directory.Lock()
	loadDirectory()
	pruneDirectory()
	var hosts []string
	for h := range directory.hosts {
		if h != self {
			hosts = append(hosts, h)
		}
	}
	mrand.Shuffle(len(hosts), func(i, j int) { hosts[i], hosts[j] = hosts[j], hosts[i] })
	sort.SliceStable(hosts, func(i, j int) bool { return directory.hosts[hosts[i]] > 0 && directory.hosts[hosts[j]] == 0 })
	if len(hosts) > 5 { // three that worked and two others
		hosts = append(hosts[:3:3], hosts[len(hosts)-2:]...)
	}
	directory.Unlock()
	client := swarmClient()
	for _, h := range hosts {
		try, cancel := context.WithTimeout(ctx, 20*time.Second)
		r, _ := http.NewRequestWithContext(try, "GET", "https://"+h+"/directory", nil)
		res, e := client.Do(r)
		var x exchange
		if e == nil {
			var b []byte
			b, e = readAllLimit(res.Body, exchangeLimit)
			res.Body.Close()
			if e == nil && (res.StatusCode != 200 || json.Unmarshal(b, &x) != nil) {
				e = fmt.Errorf("no directory")
			}
		}
		directory.Lock()
		if e == nil {
			reached++
			directory.hosts[h] = time.Now().Unix()
			merge(x)
		} else if at := directory.hosts[h]; at > 0 && time.Since(time.Unix(at, 0)) > 14*24*time.Hour {
			delete(directory.hosts, h)
		}
		directory.Unlock()
		if e == nil && len(own) > 0 {
			b, _ := json.Marshal(exchange{Listings: own[:min(len(own), 200)]})
			p, _ := http.NewRequestWithContext(try, "POST", "https://"+h+"/directory", bytes.NewReader(b))
			p.Header.Set("X-Magis-Direct", "1")
			if res, e := client.Do(p); e == nil {
				io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
				res.Body.Close()
			}
		}
		cancel()
	}
	directory.Lock()
	directory.status = fmt.Sprintf("Asked %d of %d known addresses at %s", reached, len(directory.hosts), time.Now().Format("15:04"))
	saveDirectory()
	directory.Unlock()
	return
}
func helperHost() string {
	mu.Lock()
	defer mu.Unlock()
	return network.Link
}

// checkListing makes sure the link still serves the listed file and that the
// same person signed it, before the user downloads anything.
func checkListing(ctx context.Context, x listing) error {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	r, e := http.NewRequestWithContext(ctx, "GET", x.Link+"native-meta", nil)
	if e != nil {
		return e
	}
	res, e := swarmClient().Do(r)
	if e != nil {
		return fmt.Errorf("The sender is offline right now.")
	}
	defer res.Body.Close()
	var m nativeMeta
	if res.StatusCode != 200 || readJSON(res.Body, 64<<20, &m) != nil || validManifest(&m) != nil {
		return fmt.Errorf("This listing is not available right now.")
	}
	o, e := checkOwner(keyOf(x.Link), &m)
	if e != nil {
		return e
	}
	if o.Key != x.Owner || m.Hash != x.Hash {
		return fmt.Errorf("The link does not match its listing. Nothing was opened.")
	}
	return nil
}

func directoryAction(w http.ResponseWriter, r *http.Request, action string) bool {
	if !strings.HasPrefix(action, "directory-") {
		return false
	}
	fail := func(e error) bool { http.Error(w, e.Error(), 400); return true }
	id := r.FormValue("id")
	switch action {
	case "directory-get":
	case "directory-on", "directory-off":
		changeSettings(func(s *netSettings) { s.Public = action == "directory-on" })
		pokeDirectory()
	case "directory-publish":
		key := r.FormValue("key")
		about := strings.Join(strings.Fields(r.FormValue("about")), " ")
		kind := r.FormValue("kind")
		mu.Lock()
		p := links[key]
		ok := p != nil && p.handler != nil
		private := ok && (p.Auth != "" || p.Parent != "")
		mu.Unlock()
		ident.Lock()
		loadIdentity()
		has := ident.key != nil
		ident.Unlock()
		switch {
		case !currentSettings().Public:
			return fail(fmt.Errorf("Turn on public discovery first"))
		case !ok:
			return fail(fmt.Errorf("Resume the link first"))
		case private:
			return fail(fmt.Errorf("Password-protected links cannot be listed"))
		case !has:
			return fail(fmt.Errorf("Create an identity in Settings first, so people know who listed this"))
		case r.FormValue("consent") != "yes":
			return fail(fmt.Errorf("Confirm that you want to make this public"))
		case !plainText(about, 280) || !slices.Contains(listingKinds, kind):
			return fail(fmt.Errorf("Choose a category and keep the description under 280 characters"))
		}
		// The running share was signed when it was published, which may be
		// before the identity existed. Reopen it so its signature matches.
		mu.Lock()
		busy := s.Busy || s.Path != ""
		if !busy {
			pauseLink(key)
			resumeLink(key, "", resumeQuick)
		}
		mu.Unlock()
		if busy {
			return fail(fmt.Errorf("Finish the current preparation first"))
		}
		directory.Lock()
		loadDirectory()
		if len(directory.mine) >= maxPerHost {
			directory.Unlock()
			return fail(fmt.Errorf("You can list up to %d links", maxPerHost))
		}
		directory.mine[key] = ownListing{about, kind}
		saveDirectory()
		directory.Unlock()
		time.AfterFunc(2*time.Second, pokeDirectory)
	case "directory-withdraw":
		directory.Lock()
		loadDirectory()
		delete(directory.mine, r.FormValue("key"))
		saveDirectory()
		directory.Unlock()
		pokeDirectory()
	case "directory-hide":
		directory.Lock()
		loadDirectory()
		if len(directory.hidden) < 20000 && len(id) == 32 {
			directory.hidden[id] = true
		}
		saveDirectory()
		directory.Unlock()
	case "directory-hide-all": // official identities only
		ident.Lock()
		loadIdentity()
		key := ident.key
		ident.Unlock()
		if key == nil || !isOfficial(hex.EncodeToString(key.Public().(ed25519.PublicKey))) {
			return fail(fmt.Errorf("Only an official identity can do this"))
		}
		n := notice{ID: id, At: time.Now().Unix(), Key: hex.EncodeToString(key.Public().(ed25519.PublicKey))}
		n.Sig = base64.StdEncoding.EncodeToString(ed25519.Sign(key, noticeText(n)))
		directory.Lock()
		loadDirectory()
		addNotice(n)
		saveDirectory()
		directory.Unlock()
	case "directory-host":
		host := strings.TrimSpace(r.FormValue("host"))
		if u, e := url.Parse(host); e == nil && u.Host != "" {
			host = u.Host
		}
		host = strings.TrimSuffix(host, "/")
		if !validHelper("https://" + host + "/") {
			return fail(fmt.Errorf("Enter a sharing address that ends in .ts.net"))
		}
		learnHost(host)
		pokeDirectory()
	case "directory-open":
		directory.Lock()
		loadDirectory()
		x, ok := directory.all[id]
		directory.Unlock()
		if !ok || x.Removed {
			return fail(fmt.Errorf("This listing is gone"))
		}
		if e := checkListing(r.Context(), x); e != nil {
			return fail(e)
		}
		io.WriteString(w, x.Link)
		return true
	default:
		return false
	}
	type row struct {
		ID, Name, About, Kind, Version, OwnerName, Owner, Fingerprint, Trust string
		Size, Seq                                                            int64
		Mine                                                                 bool
	}
	out := struct {
		On, Official bool
		Status       string
		Kinds        []string
		Listed       []string
		Total        int
		Items        []row
	}{On: currentSettings().Public, Kinds: listingKinds, Items: []row{}, Listed: []string{}}
	ident.Lock()
	loadIdentity()
	own := ""
	if ident.key != nil {
		own = hex.EncodeToString(ident.key.Public().(ed25519.PublicKey))
	}
	ident.Unlock()
	out.Official = isOfficial(own)
	words := strings.Fields(strings.ToLower(r.FormValue("q")))
	kind := r.FormValue("kind")
	directory.Lock()
	loadDirectory()
	pruneDirectory()
	out.Status = directory.status
	for k := range directory.mine {
		out.Listed = append(out.Listed, k)
	}
	for id, x := range directory.all {
		trust := trustOf(x.Owner)
		if x.Removed || directory.hidden[id] || trust == blocked || kind != "" && x.Kind != kind || r.FormValue("trusted") == "yes" && trust != trusted {
			continue
		}
		text := strings.ToLower(x.Name + " " + x.About + " " + x.OwnerName + " " + x.Kind)
		if slices.ContainsFunc(words, func(q string) bool { return !strings.Contains(text, q) }) {
			continue
		}
		out.Items = append(out.Items, row{id, x.Name, x.About, x.Kind, x.Version, x.OwnerName, x.Owner, fingerprint(x.Owner), trust, x.Size, x.Seq, x.Owner == own})
	}
	directory.Unlock()
	out.Total = len(out.Items)
	sort.Slice(out.Items, func(i, j int) bool {
		a, b := out.Items[i], out.Items[j]
		if (a.Trust == trusted) != (b.Trust == trusted) {
			return a.Trust == trusted
		}
		return a.Seq > b.Seq || a.Seq == b.Seq && a.ID < b.ID
	})
	out.Items = out.Items[:min(len(out.Items), 100)]
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
	return true
}

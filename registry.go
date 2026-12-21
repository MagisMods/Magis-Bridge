package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type savedShare struct {
	Key, Source, Hash, Name string
	Virtual                 bool
	Created                 int64
	Version                 string
	Auth                    string `json:",omitempty"` // stretched password
	Expires                 int64  `json:",omitempty"`
	Parent                  string `json:",omitempty"` // the link this was added to
}
type publication struct {
	limitMu  sync.Mutex
	limits   map[string]*peerThrottle
	track    *swarmTracker
	uploaded atomic.Int64
	metrics  sendMetrics
	folder   *virtualZip
	count    int
	size     int64
	savedShare
	handler  http.Handler
	activity *activity
	stopped  atomic.Bool
	latest   atomic.Pointer[string]
	switches atomic.Uint64
	direct   atomic.Int32 // open direct sessions, so one link cannot use them all
}
type card struct {
	Latest            string
	Switches          uint64
	Count             int
	Folder            bool
	Key, Name, Source string
	Version           string
	BackupLink        string
	Password          bool
	Expires           int64
	Parent            string
	Size              int64
	SentBytes         int64
	Running           bool
	Stats             State
}
type panel struct {
	LogError string
	State
	Shares  []card
	Network State
}

var network State
var links = map[string]*publication{}
var restoring string
var checkpointDir string

func loadSaved() {
	d, e := os.UserConfigDir()
	if e != nil {
		return
	}
	checkpointDir = filepath.Join(d, "MagisSend", "shares")
	entries, _ := os.ReadDir(checkpointDir)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".dat") {
			continue
		}
		b, e := os.ReadFile(filepath.Join(checkpointDir, entry.Name()))
		if e != nil {
			continue
		}
		raw, e := protect(b, false)
		if e != nil {
			continue
		}
		var z savedShare
		if json.Unmarshal(raw, &z) == nil && validShareKey(z.Key) && entry.Name() == z.Key+".dat" {
			links[z.Key] = &publication{savedShare: z}
		}
	}
}
func saveRecord(rec savedShare) error {
	if checkpointDir == "" {
		return fmt.Errorf("No application data directory")
	}
	if e := os.MkdirAll(checkpointDir, 0700); e != nil {
		return e
	}
	b, e := json.Marshal(rec)
	if e != nil {
		return e
	}
	b, e = protect(b, true)
	if e != nil {
		return e
	}
	tmp, e := os.CreateTemp(checkpointDir, "record-*")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	_, e = tmp.Write(b)
	if e == nil {
		e = tmp.Sync()
	}
	ce := tmp.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(tmp.Name(), filepath.Join(checkpointDir, rec.Key+".dat"))
}

type guarded struct {
	staged bool
	http.ResponseWriter
	p   *publication
	lim *peerThrottle
}

func (g guarded) Write(b []byte) (int, error) {
	if g.p.stopped.Load() {
		return 0, io.ErrClosedPipe
	}
	return g.ResponseWriter.Write(b)
}
func routeShare(w http.ResponseWriter, r *http.Request) {
	key, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if key == "directory" && rest == "" {
		serveDirectory(w, r)
		return
	}
	if rest == "peer" {
		serveHelper(w, r, key)
		return
	}
	mu.Lock()
	p := links[key]
	mu.Unlock()
	if p != nil && p.handler == nil {
		reason := "stopped"
		if expired(p.Expires) {
			reason = "expired"
		}
		refuseShare(w, reason)
		return
	}
	if p != nil && expired(p.Expires) {
		refuseShare(w, "expired")
		return
	}
	if p != nil {
		owner := key
		if p.Parent != "" {
			owner = p.Parent
		}
		if !allowed(w, r, owner, p.Auth) {
			return
		}
	}
	if p == nil {
		if n := backupNode(key); n != nil {
			if allowed(w, r, key, n.auth) {
				serveBackup(w, r, n, rest)
			}
			return
		}
	}
	if p == nil && isRevoked(key) {
		refuseShare(w, "revoked")
		return
	}
	if p == nil || p.handler == nil || p.stopped.Load() {
		http.NotFound(w, r)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/"+key+"/")
	if path == "more" {
		serveExtras(w, r, key)
		return
	}
	if path == "rtc" || path == "quic" || path == "tsquic" {
		p.signal(w, r, path)
		return
	}
	if p.track != nil && currentSettings().Swarm {
		if action, ok := strings.CutPrefix(path, "swarm/"); ok {
			p.track.serve(w, r, action)
			return
		}
		if path == "native-meta" {
			w.Header().Set("X-Magis-Swarm", "1")
		}
	}
	if path == "native-meta" {
		w.Header().Set("X-Magis-Direct", "1")
		w.Header().Set("X-Magis-Delta", "1") // lists content chunks of changed files
		w.Header().Set("X-Magis-Parts", "1") // accepts part of a piece
	}
	if (path == "data" || strings.HasPrefix(path, "file/")) && r.Header.Get("X-Magis-Accept") != "zstd" {
		p.indicate("HTTPS", "")
	}
	id := r.Header.Get("X-Magis-Job")
	if id == "" || len(id) > 50 {
		id, _, _ = net.SplitHostPort(r.RemoteAddr)
	}
	if path == "data" && r.Method == "GET" {
		var start int64
		if _, e := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &start); e == nil {
			defer p.track.admit(r.Context(), r.Header.Get("X-Magis-Job"), start)()
		}
	}
	p.handler.ServeHTTP(guarded{false, w, p, p.peerLimit(id)}, r)
}

var startTunnel = connect // replaced in tests, which must not sign in anywhere

func openNetwork() {
	if server != nil {
		return
	}
	network = State{Active: true, Status: "Connecting to Tailscale…"}
	server = &http.Server{Handler: http.HandlerFunc(routeShare), ReadHeaderTimeout: 15 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
	go startTunnel(server, "")
}
func pauseLink(key string) {
	p := links[key]
	if p == nil || p.handler == nil {
		return
	}
	for _, k := range childrenOf(key) {
		defer pauseLink(k)
	}
	p.stopped.Store(true)
	p.track.finish("stopped")
	links[key] = &publication{savedShare: p.savedShare, count: p.count, size: p.size}
	writeLog("STOPPED", p.Name, "Sharing stopped. Link retained.")
}
func removeLink(key string) error {
	p := links[key]
	if p == nil || restoring == key {
		return nil
	}
	for _, k := range childrenOf(key) {
		if e := removeLink(k); e != nil {
			return e
		}
	}
	os.Remove(scanPath(key))
	os.Remove(filepath.Join(checkpointDir, key+".sources"))
	e := os.Remove(filepath.Join(checkpointDir, key+".dat"))
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	p.stopped.Store(true)
	rememberRevoked(key)
	p.track.finish("revoked")
	writeLog("REVOKED", p.Name, "Link removed by sender")
	delete(links, key)
	for _, l := range links {
		if l.handler != nil {
			return nil
		}
	}
	if server != nil && !helping() {
		// Stop accepting at once, but let waiting peers hear the revocation.
		go func(srv *http.Server) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			srv.Shutdown(ctx)
			srv.Close()
		}(server)
		server = nil
	}
	if server == nil {
		network = State{}
	}
	return nil
}
func publish(key string) error {
	i := ready
	if i == nil {
		return fmt.Errorf("Select the source again")
	}
	src := s.Path
	if currentZip != nil {
		src = currentZip.files[0].source.path
	}
	src, e := filepath.Abs(src)
	if e != nil {
		return e
	}
	if j, e := os.Stat(src); e != nil || !os.SameFile(i, j) || !i.ModTime().Equal(j.ModTime()) || i.Size() != j.Size() {
		return fmt.Errorf("Source changed. Check it again.")
	}
	rec := savedShare{Key: key, Source: src, Hash: s.Hash, Name: filepath.Base(src), Virtual: s.Virtual, Created: time.Now().UnixNano(), Version: shareVersion}
	if key == "" {
		rec.Key = shortShareKey()
		if options.Parent != "" {
			if e := checkExtra(options.Parent, src); e != nil {
				return e
			}
			from := links[options.Parent]
			rec.Parent, rec.Auth, rec.Expires = options.Parent, from.Auth, from.Expires
		} else {
			rec.Expires = options.Expires
			if rec.Auth, e = passwordAuth(rec.Key, options.Password); e != nil {
				return e
			}
		}
		if e := saveRecord(rec); e != nil {
			return fmt.Errorf("Could not save resume information: %w", e)
		}
	} else {
		p := links[key]
		if p == nil || p.Hash != s.Hash || p.Source != src || p.Virtual != s.Virtual {
			return fmt.Errorf("Source changed. The old link was not reopened. Create a new share.")
		}
		rec = p.savedShare
		shareVersion = rec.Version
		if expired(rec.Expires) {
			return fmt.Errorf("This link has expired. Change its expiry to reopen it.")
		}
		if rec.Parent == "" {
			go resumeExtras(key)
		}
	}
	rememberAuth(rec.Key, rec.Auth)
	tracker = &activity{name: rec.Name}
	writeLog("READY", rec.Name, "Source checked. Share prepared.")
	blocks := len(blockHashes)
	if currentZip != nil {
		blocks = len(currentZip.blocks)
	}
	p := &publication{savedShare: rec, handler: download(s.Path, rec, i), activity: tracker, track: newTracker(rec.Key, rec.Hash, rec.Auth, blocks)}
	if checkpointDir != "" {
		p.track.loadNames(filepath.Join(checkpointDir, rec.Key+".sources"))
	}
	saveScan(rec.Key, src, rec.Hash, i, currentZip, blockHashes)
	p.folder = currentZip
	p.count = 1
	p.size = s.Size
	if currentZip != nil {
		p.count = 0
		p.size = 0
		for _, item := range currentZip.files {
			if !item.Dir {
				p.count++
				p.size += item.Size
			}
		}
	} else {
		p.size = i.Size()
	}
	if old := links[rec.Key]; old != nil {
		p.uploaded.Store(old.uploaded.Load())
	}
	links[rec.Key] = p
	if server == nil {
		sent.Store(0)
	}
	openNetwork()
	s = State{}
	currentZip = nil
	blockHashes = nil
	ready = nil
	tracker = nil
	options = shareOptions{}
	return nil
}

const (
	resumeQuick  = iota // sizes and dates, then a full check if they differ
	resumeDeep          // always hash everything
	resumeUpdate        // accept changed files as a new version of the link
)

// resumeLink reopens a stopped share. moved points it at files that were moved
// or renamed on disk; they must still match the original exactly. Caller holds mu.
func resumeLink(key, moved string, mode int) {
	p := links[key]
	if p == nil || p.handler != nil || s.Busy {
		return
	}
	original := p
	if moved != "" {
		moved, e := filepath.Abs(moved)
		if e != nil || filepath.Base(moved) != p.Name {
			s = State{Error: "Choose the moved file or folder. It must keep the name " + p.Name}
			return
		}
		next := &publication{savedShare: p.savedShare, count: p.count, size: p.size}
		next.uploaded.Store(p.uploaded.Load())
		next.Source = moved
		p = next
		links[key] = p
	}
	restoring = key
	s = State{Busy: true, Status: "Rechecking " + p.Name}
	cancel = make(chan struct{})
	currentZip = nil
	go func(stop chan struct{}) {
		i, e := os.Stat(p.Source)
		var v *virtualZip
		var hash string
		var blocks []string
		quick := false
		if mode == resumeQuick {
			if info, zip, known, err := quickScan(p.savedShare, stop); err == nil {
				i, v, blocks, e, hash, quick = info, zip, known, nil, p.Hash, true
				writeLog("CHECK", p.Name, "Sizes and dates unchanged. Pieces are verified as they are sent.")
			}
		}
		if e == nil && i.IsDir() != p.Virtual {
			e = fmt.Errorf("Source type changed")
		}
		if e == nil && !quick {
			if p.Virtual {
				v, e = prepareFolder(p.Source, stop)
				if e == nil {
					hash = fmt.Sprintf("%x", v.whole.Sum(nil))
				}
			} else {
				hash, e = digest(p.Source, stop)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		restoring = ""
		select {
		case <-stop:
			e = fmt.Errorf("Canceled")
		default:
		}
		if e == nil {
			if quick {
				blockHashes = blocks
			}
			ready = i
			currentZip = v
			s = State{Virtual: p.Virtual, Path: p.Source, Hash: hash}
			if p.Virtual {
				s.Path = p.Name + ".zip"
			}
			changed := mode == resumeUpdate && hash != p.Hash
			if changed {
				next := &publication{savedShare: p.savedShare}
				next.uploaded.Store(p.uploaded.Load())
				next.Hash = hash
				if v := detectVersion(p.Source); !v.Conflict {
					next.Version = v.Version
				}
				p = next
				links[key] = p
			}
			e = publish(key)
			if e == nil && changed {
				writeLog("UPDATED", p.Name, "The link now serves the current files.")
			}
			if e == nil && p != original {
				if se := saveRecord(p.savedShare); se != nil {
					writeLog("ERROR", p.Name, "New location could not be saved: "+se.Error())
				}
			}
		}
		if e != nil && p != original && links[key] == p {
			links[key] = original
		}
		if e != nil {
			writeLog("UNSUCCESSFUL", p.Name, "Could not resume. "+e.Error())
			s = State{Error: e.Error()}
			currentZip = nil
			ready = nil
		}
	}(cancel)
}
func snapshot() panel {
	journal.Lock()
	out := panel{State: s, Network: network, LogError: journal.err}
	journal.Unlock()
	out.Online = network.Online
	out.Sent = sent.Load()
	for key, p := range links {
		c := card{Count: p.count, Folder: p.Virtual, Size: p.size, SentBytes: p.uploaded.Load(), Key: key, Version: p.Version, Name: p.Name, Source: p.Source, Running: p.handler != nil, Password: p.Auth != "", Expires: p.Expires, Parent: p.Parent}
		if last := p.latest.Load(); last != nil {
			c.Latest = *last
			c.Switches = p.switches.Load()
		}
		if c.Running {
			if network.Link != "" {
				c.Stats.Link = network.Link + key + "/"
				c.BackupLink = backupLink(c.Stats.Link, p.Hash, p.track.helpers())
			}
			p.activity.snapshot(&c.Stats)
			out.Users += c.Stats.Users
		}
		out.Shares = append(out.Shares, c)
	}
	sort.Slice(out.Shares, func(i, j int) bool { return links[out.Shares[i].Key].Created > links[out.Shares[j].Key].Created })
	return out
}

func (g guarded) Unwrap() http.ResponseWriter { return g.ResponseWriter }

// rerollLink revokes the previous capability and rechecks the source before
// publishing the replacement. Caller holds mu.
func rerollLink(key string) error {
	p := links[key]
	if p == nil {
		return fmt.Errorf("Share not found")
	}
	if s.Busy || s.Path != "" {
		return fmt.Errorf("Finish the current preparation first")
	}
	if p.Parent != "" {
		return fmt.Errorf("Generate a new link for the share this file was added to")
	}
	if p.Auth != "" {
		return fmt.Errorf("A protected link cannot be regenerated without its password. Remove the password first, or create a new share.")
	}
	next, e := rekey(key, "")
	if e != nil {
		return e
	}
	for _, k := range childrenOf(key) {
		if _, e := rekey(k, next); e != nil {
			return e
		}
	}
	resumeLink(next, "", resumeQuick)
	return nil
}

// rekey gives a stopped or running share a new address and revokes the old one.
func rekey(key, parent string) (string, error) {
	p := links[key]
	rec := p.savedShare
	rec.Key = shortShareKey()
	rec.Parent = parent
	if err := saveRecord(rec); err != nil {
		return "", err
	}
	if err := os.Remove(filepath.Join(checkpointDir, key+".dat")); err != nil {
		_ = os.Remove(filepath.Join(checkpointDir, rec.Key+".dat"))
		return "", fmt.Errorf("Could not revoke old link: %w", err)
	}
	os.Rename(scanPath(key), scanPath(rec.Key))
	os.Remove(filepath.Join(checkpointDir, key+".sources"))
	p.stopped.Store(true)
	rememberRevoked(key)
	p.track.finish("revoked")
	delete(links, key)
	links[rec.Key] = &publication{savedShare: rec, count: p.count, size: p.size}
	writeLog("REROLLED", rec.Name, "Previous link revoked. Rechecking replacement.")
	return rec.Key, nil
}

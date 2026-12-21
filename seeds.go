package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// A seed keeps sharing a finished or existing copy with other holders of the
// same link. Records contain the link, so they are protected like share records.
type seedRecord struct {
	Version        int
	Link, Path     string
	Folder, Paused bool
	Parts          []segment
	Meta           nativeMeta
	Have           bitset
	Size, Modified int64
	Uploaded       int64
	Added          int64
	Who            identity // keeps the same source number
	Auth           string   // stretched link password
}
type seed struct {
	seedRecord
	node   *swarmNode
	closer func()
	stop   context.CancelFunc
	status string
	busy   bool
}

const maxSeeds = 64

// Seeding pauses if the sender has not been reachable for this long, so a
// deleted link cannot live on indefinitely.
const senderGrace = 72 * time.Hour

var seeds struct {
	sync.Mutex
	closing sync.WaitGroup
	loaded  bool
	dir     string
	all     map[string]*seed
}

func seedID(link, hash string) string {
	h := sha256.Sum256([]byte(link + "\n" + hash))
	return hex.EncodeToString(h[:12])
}
func shareKey(u *url.URL) string { return path.Base(strings.TrimRight(u.Path, "/")) }
func swarmClient() *http.Client {
	return &http.Client{Transport: swarmTransport{}, Timeout: 40 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return fmt.Errorf("Redirect refused") }}
}

type swarmTransport struct{}

func (swarmTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return http.DefaultTransport.RoundTrip(withAuth(r))
}

func loadSeeds() {
	if seeds.loaded {
		return
	}
	seeds.loaded = true
	seeds.all = map[string]*seed{}
	if seeds.dir == "" {
		d, e := os.UserConfigDir()
		if e != nil {
			return
		}
		seeds.dir = filepath.Join(d, "MagisSend", "swarm")
	}
	entries, _ := os.ReadDir(seeds.dir)
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".dat")
		if i, e := entry.Info(); !ok || e != nil || !i.Mode().IsRegular() || i.Size() > 128<<20 || len(seeds.all) >= maxSeeds {
			continue
		}
		b, e := os.ReadFile(filepath.Join(seeds.dir, entry.Name()))
		if e == nil {
			b, e = protect(b, false)
		}
		var r seedRecord
		if e != nil || json.Unmarshal(b, &r) != nil || r.Version != 1 || seedID(r.Link, r.Meta.Hash) != id || validManifest(&r.Meta) != nil || !r.Have.valid(len(r.Meta.Blocks)) {
			continue
		}
		seeds.all[id] = &seed{seedRecord: r, status: "Stopped"}
	}
}
func (s *seed) save() error {
	if s.node != nil {
		have, _, _, _ := s.node.store.snapshot()
		s.Have = have
		s.Who = identity{s.node.id, s.node.token, s.node.backups()}
		s.Uploaded += s.node.uploaded.Swap(0)
	}
	b, e := json.Marshal(s.seedRecord)
	if e == nil {
		b, e = protect(b, true)
	}
	if e != nil {
		return e
	}
	return writeAtomic(filepath.Join(seeds.dir, seedID(s.Link, s.Meta.Hash)+".dat"), b)
}

// halt stops serving. Caller holds the seeds lock.
func (s *seed) halt(status string) {
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
	if s.node != nil {
		s.save()
		n, closer := s.node, s.closer
		s.node, s.closer = nil, nil
		n.store.swap(nil)
		closer()
		seeds.closing.Add(1)
		go func() { defer seeds.closing.Done(); n.close() }()
	}
	s.status = status
}

// begin opens local data, rechecks it if it changed, and joins the swarm.
// Caller holds the seeds lock.
func (s *seed) begin() {
	if s.busy || s.node != nil {
		return
	}
	s.busy = true
	s.status = "Checking files"
	ctx, stop := context.WithCancel(context.Background())
	s.stop = stop
	rec := s.seedRecord
	go func() {
		read, closer, info, e := rec.open()
		var store *blockStore
		if e == nil {
			store = newStore(&rec.Meta, read)
			if !rec.Folder && rec.Have.count() > 0 && info.Size() == rec.Size && info.ModTime().UnixNano() == rec.Modified {
				// Unchanged since it was verified. Pieces are hashed again when served.
				for i := range rec.Meta.Blocks {
					store.set(i, rec.Have.has(i))
				}
			} else {
				e = store.recheck(ctx, len(rec.Meta.Blocks), func(done int) {
					seeds.Lock()
					s.status = fmt.Sprintf("Checking files %d%%", done*100/len(rec.Meta.Blocks))
					seeds.Unlock()
				})
			}
			if _, n, _, _ := store.snapshot(); e == nil && n == 0 {
				e = fmt.Errorf("No matching pieces were found in this file or folder")
			}
		}
		seeds.Lock()
		defer seeds.Unlock()
		s.busy = false
		if e != nil || ctx.Err() != nil {
			if closer != nil {
				closer()
			}
			if ctx.Err() == nil {
				s.status = e.Error()
				s.stop = nil
			} else if c := currentSettings(); c.Swarm && c.KeepSeeding && !s.Paused && seeds.all[seedID(s.Link, s.Meta.Hash)] == s {
				s.begin() // resumed while the canceled check was winding down
			}
			return
		}
		s.Size, s.Modified = info.Size(), info.ModTime().UnixNano()
		u, _ := url.Parse(s.Link)
		rememberAuth(shareKey(u), s.Auth)
		s.run(ctx, startNode(context.Background(), swarmClient(), s.Link, shareKey(u), &rec.Meta, store, rec.Who), closer)
	}()
}
func (s *seed) run(ctx context.Context, n *swarmNode, closer func()) {
	n.seeding.Store(true)
	s.node, s.closer, s.status = n, closer, "Seeding"
	if e := s.save(); e != nil {
		writeLog("ERROR", s.Meta.Name, "Seeding state could not be saved: "+e.Error())
	}
	go func() {
		heard := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			switch n.state.Load() {
			case ownerOnline, ownerStopped:
				heard = time.Now()
			}
			revoked := n.state.Load() == ownerRevoked
			if !revoked && time.Since(heard) < senderGrace {
				continue
			}
			seeds.Lock()
			if s.node == n {
				if revoked {
					s.halt("Link removed by sender")
					id := seedID(s.Link, s.Meta.Hash)
					os.Remove(filepath.Join(seeds.dir, id+".dat"))
					delete(seeds.all, id)
					writeLog("STOPPED", s.Meta.Name, "Sender removed the link. Seeding ended. Files kept.")
				} else {
					s.halt("Sender unreachable for 72 hours")
				}
			}
			seeds.Unlock()
			return
		}
	}()
}
func (r *seedRecord) open() (func(int, []byte) error, func(), os.FileInfo, error) {
	info, e := os.Lstat(r.Path)
	if e != nil {
		return nil, nil, nil, fmt.Errorf("Files not found. They may have been moved.")
	}
	if r.Folder {
		root, e := os.OpenRoot(r.Path)
		if e != nil {
			return nil, nil, nil, e
		}
		l := &library{root: root, parts: r.Parts, names: findRenamed(root, r.Parts)}
		return func(i int, b []byte) error {
			if !l.fill(context.Background(), int64(i)*chunkSize, b) {
				return fmt.Errorf("not available")
			}
			return nil
		}, func() { root.Close() }, info, nil
	}
	if !info.Mode().IsRegular() || info.Size() != r.Meta.Size {
		return nil, nil, nil, fmt.Errorf("This file does not match the share")
	}
	f, e := os.Open(r.Path)
	if e != nil {
		return nil, nil, nil, e
	}
	return fileReader(f), func() { f.Close() }, info, nil
}

// refreshSeeds applies the swarm and seeding switches.
func refreshSeeds() {
	seeds.Lock()
	defer seeds.Unlock()
	loadSeeds()
	c := currentSettings()
	for _, s := range seeds.all {
		if c.Swarm && c.KeepSeeding && !s.Paused {
			s.begin()
		} else {
			s.halt("Stopped")
		}
	}
}

// adoptSeed hands a finished download's live swarm membership to the seed list.
func adoptSeed(link string, n *swarmNode, final string) error {
	f, e := os.Open(final)
	if e != nil {
		return e
	}
	info, e := f.Stat()
	if e != nil {
		f.Close()
		return e
	}
	seeds.Lock()
	defer seeds.Unlock()
	loadSeeds()
	id := seedID(link, n.m.Hash)
	if seeds.all[id] != nil || len(seeds.all) >= maxSeeds {
		f.Close()
		return fmt.Errorf("Already seeding this share, or the seed list is full")
	}
	n.store.swap(fileReader(f))
	ctx, stop := context.WithCancel(context.Background())
	s := &seed{seedRecord: seedRecord{Version: 1, Auth: n.auth, Link: link, Path: final, Meta: *n.m, Size: info.Size(), Modified: info.ModTime().UnixNano(), Added: time.Now().Unix()}, stop: stop}
	seeds.all[id] = s
	s.run(ctx, n, func() { f.Close() })
	return nil
}

// addSeed verifies files the user already has against an original share link.
func addSeed(ctx context.Context, raw, local, password string) error {
	c := currentSettings()
	if !c.Swarm || !c.KeepSeeding {
		return fmt.Errorf("Turn on Private swarm and Keep seeding first")
	}
	u, e := nativeURL(raw)
	if e != nil {
		return e
	}
	if e = enterPassword(raw, password); e != nil {
		return e
	}
	local, e = filepath.Abs(strings.Trim(local, " \""))
	if e != nil {
		return e
	}
	info, e := os.Lstat(local)
	if e != nil || !(info.IsDir() || info.Mode().IsRegular()) {
		return fmt.Errorf("Choose an existing file or folder")
	}
	client := swarmClient()
	get := func(endpoint string) (*http.Response, error) {
		r, e := http.NewRequestWithContext(ctx, "GET", u.String()+endpoint, nil)
		if e != nil {
			return nil, e
		}
		return client.Do(r)
	}
	res, e := get("native-meta")
	if e != nil {
		return fmt.Errorf("The sender could not be reached. They need to be online to add existing files.")
	}
	defer res.Body.Close()
	if res.Header.Get("X-Magis-Share") == "password" {
		return errPassword
	}
	var m nativeMeta
	if res.StatusCode != 200 || readJSON(res.Body, 64<<20, &m) != nil || validManifest(&m) != nil {
		return fmt.Errorf("Invalid share")
	}
	if res.Header.Get("X-Magis-Swarm") != "1" {
		return fmt.Errorf("The sender has not enabled private swarm")
	}
	r := seedRecord{Version: 1, Auth: linkAuth(shareKey(u)), Link: u.String(), Path: local, Folder: info.IsDir(), Meta: m, Added: time.Now().Unix(), Have: newBits(len(m.Blocks))}
	if r.Folder {
		l, e := loadLibrary(local, m.Size, get)
		if e != nil {
			return e
		}
		l.root.Close()
		r.Parts = l.parts
	} else if info.Size() != m.Size {
		return fmt.Errorf("This file is a different size from the shared file")
	}
	seeds.Lock()
	defer seeds.Unlock()
	loadSeeds()
	id := seedID(r.Link, m.Hash)
	if seeds.all[id] != nil {
		return fmt.Errorf("This share is already in your seed list")
	}
	if len(seeds.all) >= maxSeeds {
		return fmt.Errorf("The seed list is full")
	}
	s := &seed{seedRecord: r}
	if e := s.save(); e != nil {
		return fmt.Errorf("Could not save seeding state")
	}
	seeds.all[id] = s
	s.begin()
	return nil
}

type seedView struct {
	nodeView
	ID, Path, Status string
	Paused           bool
	Size             int64
	BackupLink       string
}
type swarmState struct {
	Settings    netSettings
	UploadCap   float64
	DownloadCap float64
	Queue       float64
	Downloads   []nodeView
	Seeds       []seedView
	Shares      []sharedSwarm
}
type sharedSwarm struct {
	Name            string
	Peers, Complete int
	Fastest         int
	FastestSpeed    int64
}

func swarmAction(w http.ResponseWriter, r *http.Request, action string) bool {
	switch action {
	case "swarm-state":
	case "swarm-add":
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		if e := addSeed(ctx, r.FormValue("link"), r.FormValue("path"), r.FormValue("password")); e != nil {
			http.Error(w, e.Error(), 400)
			return true
		}
	case "swarm-pause", "swarm-resume", "swarm-remove":
		seeds.Lock()
		loadSeeds()
		id := r.FormValue("id")
		if s := seeds.all[id]; s != nil {
			switch action {
			case "swarm-pause":
				s.Paused = true
				s.halt("Paused")
				s.save()
			case "swarm-resume":
				s.Paused = false
				s.save()
				if c := currentSettings(); c.Swarm && c.KeepSeeding {
					s.begin()
				}
			case "swarm-remove":
				s.halt("Removed")
				os.Remove(filepath.Join(seeds.dir, id+".dat"))
				delete(seeds.all, id)
			}
		}
		seeds.Unlock()
	default:
		return false
	}
	out := swarmState{Settings: currentSettings(), Seeds: []seedView{}, Shares: []sharedSwarm{}}
	bandwidth.Lock()
	out.UploadCap, out.DownloadCap, out.Queue = bandwidth.upCap, bandwidth.downCap, float64(bandwidth.queue)/float64(time.Millisecond)
	bandwidth.Unlock()
	for _, j := range activeJobs() {
		if n := j.node.Load(); n != nil {
			out.Downloads = append(out.Downloads, n.view())
		}
	}
	sort.Slice(out.Downloads, func(i, j int) bool { return out.Downloads[i].Name < out.Downloads[j].Name })
	seeds.Lock()
	for id, s := range seeds.all {
		v := seedView{ID: id, Path: s.Path, Status: s.status, Paused: s.Paused, Size: s.Meta.Size}
		v.nodeView = nodeView{Name: s.Meta.Name, Percent: s.Have.count() * 100 / max(1, len(s.Meta.Blocks)), Sources: []sourceView{}}
		if s.node != nil {
			v.nodeView = s.node.view()
			if own := helperBase(); own != "" {
				v.BackupLink = backupLink(s.Link, s.Meta.Hash, s.node.backups())
			}
		}
		v.Uploaded += s.Uploaded
		out.Seeds = append(out.Seeds, v)
	}
	seeds.Unlock()
	sort.Slice(out.Seeds, func(i, j int) bool { return out.Seeds[i].Name+out.Seeds[i].ID < out.Seeds[j].Name+out.Seeds[j].ID })
	mu.Lock()
	for _, p := range links {
		if p.track != nil && p.handler != nil && out.Settings.Swarm {
			peers, complete, fast := p.track.totals()
			out.Shares = append(out.Shares, sharedSwarm{p.Name, peers, complete, fast.Serial, fast.Speed})
		}
	}
	mu.Unlock()
	sort.Slice(out.Shares, func(i, j int) bool { return out.Shares[i].Name < out.Shares[j].Name })
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
	return true
}

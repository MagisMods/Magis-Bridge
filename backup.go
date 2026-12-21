package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// When the sender is offline, people who opted in as helpers also act as the
// swarm's meeting point. A link can carry their addresses together with the
// fingerprint of the original file, so a helper cannot substitute another one.
const maxBackups = 6

type identity struct {
	ID, Token string
	Backups   []string
}

// linkBackups reads the optional part after # in a share link.
func linkBackups(raw string) (hash string, bases []string) {
	_, frag, _ := strings.Cut(raw, "#")
	q, e := url.ParseQuery(frag)
	if e != nil {
		return
	}
	if b, e := base64.RawURLEncoding.DecodeString(q.Get("h")); e == nil && len(b) == 32 {
		hash = hex.EncodeToString(b)
	}
	for _, h := range strings.Split(q.Get("b"), ",") {
		if base := "https://" + h + "/"; validHelper(base) && len(bases) < maxBackups {
			bases = append(bases, base)
		}
	}
	return
}
func backupLink(link, hash string, bases []string) string {
	b, e := hex.DecodeString(hash)
	if e != nil || len(bases) == 0 {
		return ""
	}
	var hosts []string
	for _, x := range bases[:min(len(bases), 3)] {
		hosts = append(hosts, strings.TrimSuffix(strings.TrimPrefix(x, "https://"), "/"))
	}
	return link + "#h=" + base64.RawURLEncoding.EncodeToString(b) + "&b=" + strings.Join(hosts, ",")
}

// knownSwarm lets an unfinished download rejoin after a restart. It holds the
// link, so it is protected, and it is deleted when the download completes.
type knownSwarm struct {
	Version    int
	Link, Hash string
	Auth       string
	identity
	When int64
}

func knownPath(link string) string {
	seeds.Lock()
	defer seeds.Unlock()
	loadSeeds()
	if seeds.dir == "" {
		return ""
	}
	return filepath.Join(seeds.dir, "known", seedID(link, "")+".dat")
}
func loadKnown(link string) (k knownSwarm) {
	path := knownPath(link)
	b := smallFile(path, 64<<10)
	if b == nil {
		return
	}
	b, e := protect(b, false)
	if e != nil || json.Unmarshal(b, &k) != nil || k.Version != 1 || k.Link != link || len(k.Hash) != 64 {
		return knownSwarm{}
	}
	k.identity = k.identity.clean()
	return
}
func (k knownSwarm) save() {
	k.Version, k.When = 1, time.Now().Unix()
	b, _ := json.Marshal(k)
	if b, e := protect(b, true); e == nil {
		path := knownPath(k.Link)
		if path != "" {
			writeAtomic(path, b)
			pruneKnown(filepath.Dir(path))
		}
	}
}
func pruneKnown(dir string) {
	list, _ := os.ReadDir(dir)
	for _, x := range list {
		if i, e := x.Info(); e == nil && time.Since(i.ModTime()) > 30*24*time.Hour {
			os.Remove(filepath.Join(dir, x.Name()))
		}
	}
}

// clean drops anything malformed from a stored or received identity.
func (i identity) clean() identity {
	if !validPeerID(i.ID) || len(i.Token) != 48 {
		i.ID, i.Token = newPeerID(), token()
	}
	var ok []string
	for _, b := range i.Backups {
		if validHelper(b) && !slices.Contains(ok, b) && len(ok) < maxBackups {
			ok = append(ok, b)
		}
	}
	i.Backups = ok
	return i
}

// backups lists meeting points this node knows, in an order everyone shares.
func (n *swarmNode) backups() []string {
	n.mu.Lock()
	set := slices.Clone(n.spare)
	for _, k := range n.known {
		if k.base != "" {
			set = append(set, k.base)
		}
	}
	n.mu.Unlock()
	if own := helperBase(); own != "" {
		set = append(set, own)
	}
	sort.Strings(set)
	return slices.Compact(set)[:min(len(slices.Compact(set)), maxBackups)]
}

// findBackup announces to the first reachable meeting point. Because everyone
// uses the same order, people end up at the same one.
func (n *swarmNode) findBackup(q trackerCall) (trackerReply, error) {
	for _, base := range n.backups() {
		n.mu.Lock()
		wait := time.Until(n.resting[base])
		n.mu.Unlock()
		if wait > 0 {
			continue
		}
		ctx, cancel := context.WithTimeout(n.ctx, 8*time.Second)
		out, e := n.callAt(ctx, base, "announce", q)
		cancel()
		if e == nil {
			if old := n.backup.Swap(&base); old == nil || *old != base {
				writeLog("SWARM", n.m.Name, "Sender offline. Using a backup meeting point.")
			}
			return out, nil
		}
		n.mu.Lock()
		n.resting[base] = time.Now().Add(30 * announcePeriod / 5)
		n.mu.Unlock()
	}
	n.backup.Store(nil)
	return trackerReply{}, fmt.Errorf("no meeting point is reachable")
}

// callAt talks to a backup. Its answers never change what this node believes
// about the sender, so a helper cannot pause or remove someone else's share.
func (n *swarmNode) callAt(ctx context.Context, base, action string, q trackerCall) (out trackerReply, e error) {
	q.ID, q.Secret, q.Hash, q.Serial = n.id, n.token, n.m.Hash, int(n.serial.Load())
	b, _ := json.Marshal(q)
	r, e := http.NewRequestWithContext(ctx, "POST", base+n.key+"/swarm/"+action, bytes.NewReader(b))
	if e != nil {
		return
	}
	r.Header.Set("X-Magis-Direct", "1")
	if x := backupNode(n.key); x != nil && base == helperBase() {
		w := httptest.NewRecorder()
		x.track.serve(w, r, action) // the same list everyone else is given
		if w.Code != 200 {
			return out, fmt.Errorf("meeting point returned %d", w.Code)
		}
		return out, json.Unmarshal(w.Body.Bytes(), &out)
	}
	res, e := n.client.Do(r)
	if e != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return out, fmt.Errorf("meeting point returned %d", res.StatusCode)
	}
	return out, readJSON(res.Body, trackerMailbox*signalLimit*2, &out)
}

// backupNode finds the most complete swarm this helper can answer for.
func backupNode(key string) (best *swarmNode) {
	if c := currentSettings(); !c.Swarm || !c.Helper {
		return nil
	}
	have := -1
	helperNodes.Range(func(_, v any) bool {
		n := v.(*swarmNode)
		if st := n.state.Load(); n.key == key && st != ownerStopped && st != ownerRevoked {
			if _, c, _, _ := n.store.snapshot(); c > have {
				best, have = n, c
			}
		}
		return true
	})
	return
}

// serveBackup answers the parts of the share link that work without the
// sender: the file list, the meeting point and pieces held here.
func serveBackup(w http.ResponseWriter, r *http.Request, n *swarmNode, path string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if action, ok := strings.CutPrefix(path, "swarm/"); ok {
		n.track.serve(w, r, action)
		return
	}
	switch path {
	case "native-meta":
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Magis-Swarm", "1")
		w.Header().Set("X-Magis-Backup", "1")
		json.NewEncoder(w).Encode(n.m)
	case "progress":
		w.WriteHeader(204)
	default:
		http.Error(w, "The sender is offline", 503)
	}
}

// findManifest asks the sender first, then backups that offer the same file.
func findManifest(ctx context.Context, u *url.URL, raw string, get func(string) (*http.Response, error)) (res *http.Response, spare []string, known knownSwarm, e error) {
	hash, bases := linkBackups(raw)
	known = loadKnown(u.String())
	spare = append(slices.Clone(bases), known.Backups...)
	res, e = get("native-meta")
	if e == nil && (res.StatusCode == 200 || res.Header.Get("X-Magis-Share") != "" || res.StatusCode == 423) {
		return
	}
	if ctx.Err() != nil {
		return
	}
	if e == nil {
		res.Body.Close()
		e = fmt.Errorf("The sender could not be reached")
	}
	if known.Hash != "" {
		hash = known.Hash
	}
	if hash == "" || len(spare) == 0 {
		return
	}
	if !currentSettings().Swarm {
		return nil, spare, known, fmt.Errorf("The sender is offline. Turn on Private swarm to use backup sources.")
	}
	client := swarmClient()
	for _, base := range spare {
		r, _ := http.NewRequestWithContext(ctx, "GET", base+shareKey(u)+"/native-meta", nil)
		x, err := client.Do(r)
		if err != nil {
			continue
		}
		var m nativeMeta
		b, err := readAllLimit(x.Body, 64<<20)
		x.Body.Close()
		if x.StatusCode != 200 || err != nil || json.Unmarshal(b, &m) != nil || m.Hash != hash {
			continue
		}
		x.Body = nopBody(b)
		writeLog("SWARM", m.Name, "Sender offline. Joined through a backup source.")
		return x, spare, known, nil
	}
	return nil, spare, known, fmt.Errorf("The sender is offline and no backup source could be reached. Progress is kept.")
}

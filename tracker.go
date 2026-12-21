package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net/http"
	"sort"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// The sender's share link doubles as the meeting point for its private swarm.
// Only holders of the link can reach it. It introduces peers and relays their
// connection offers. It never sees or vouches for piece data.
const (
	trackerPeers   = 256
	trackerExpiry  = 50 * time.Second
	trackerList    = 30
	trackerMailbox = 24
	signalLimit    = 48 << 10
)

type swarmSignal struct {
	From, To, Kind string
	Body           json.RawMessage
	MAC            []byte
}
type swarmPeer struct {
	ID     string
	Serial int
	Have   int
	Speed  int64  `json:",omitempty"` // upload speed others measured
	Base   string `json:",omitempty"` // HTTPS helper address
}
type trackerCall struct {
	ID, Secret, Hash string
	Have             int
	Serial           int          `json:",omitempty"` // number given earlier, for backups
	Job              string       `json:",omitempty"`
	Base             string       `json:",omitempty"`
	Rates            []peerRate   `json:",omitempty"`
	Signal           *swarmSignal `json:",omitempty"`
}
type trackerReply struct {
	Serial  int           `json:",omitempty"`
	Peers   []swarmPeer   `json:",omitempty"`
	Signals []swarmSignal `json:",omitempty"`
	Given   bitset        `json:",omitempty"` // pieces the sender already handed out
}
type trackedPeer struct {
	swarmPeer
	secret [32]byte
	seen   time.Time
	box    []swarmSignal
	wake   chan struct{}
	limit  *rate.Limiter
	job    string
	rates  []peerRate
}
type swarmTracker struct {
	sync.Mutex
	secret   []byte
	hash     string
	serial   int
	peers    map[string]*trackedPeer
	ended    string
	blocks   int
	borrowed bool // run by a helper while the sender is offline
	path     string
	saving   bool
	names    map[string]sourceName

	given      bitset
	ranked     time.Time
	queue      []*waiter
	sending    int
	allowed    int
	tuner      laneTuner
	tuned      time.Time
	tunedBytes int64
	end        chan struct{}
}

func swarmSecret(key, hash, auth string) []byte {
	h := hmac.New(sha256.New, []byte(key+auth))
	h.Write([]byte("magis-swarm-1\n" + hash))
	return h.Sum(nil)
}
func (s *swarmSignal) mac(secret []byte) []byte {
	h := hmac.New(sha256.New, secret)
	fmt.Fprintf(h, "%s\n%s\n%s\n", s.Kind, s.From, s.To)
	h.Write(s.Body)
	return h.Sum(nil)
}
func (s *swarmSignal) valid(secret []byte) bool {
	return s != nil && validPeerID(s.From) && validPeerID(s.To) && s.From != s.To && (s.Kind == "offer" || s.Kind == "answer") &&
		len(s.Body) > 0 && len(s.Body) <= signalLimit && hmac.Equal(s.MAC, s.mac(secret))
}
func validPeerID(id string) bool {
	b, e := hex.DecodeString(id)
	return e == nil && len(b) == 16 && hex.EncodeToString(b) == id
}
func newPeerID() string { b := make([]byte, 16); rand.Read(b); return hex.EncodeToString(b) }
func newTracker(key, hash, auth string, blocks int) *swarmTracker {
	return &swarmTracker{blocks: blocks, secret: swarmSecret(key, hash, auth), hash: hash, peers: map[string]*trackedPeer{}, end: make(chan struct{})}
}

// finish tells waiting peers that the sender stopped or revoked the link.
func (t *swarmTracker) finish(reason string) {
	if t == nil {
		return
	}
	t.Lock()
	defer t.Unlock()
	if t.ended == "" {
		t.ended = reason
		close(t.end)
	}
}

// Source numbers are kept between runs and never given to someone else. The
// file holds random per-share identifiers only.
type sourceName struct {
	Serial int
	Secret []byte
}
type sourceFile struct {
	Last  int
	Names map[string]sourceName
}

func (t *swarmTracker) loadNames(path string) {
	t.Lock()
	defer t.Unlock()
	t.path, t.names = path, map[string]sourceName{}
	var f sourceFile
	if json.Unmarshal(smallFile(path, 4<<20), &f) == nil && f.Last >= 0 && f.Last < 1<<30 {
		t.serial = f.Last
		for id, n := range f.Names {
			if validPeerID(id) && n.Serial > 0 && n.Serial <= f.Last && len(n.Secret) == 32 {
				t.names[id] = n
			}
		}
	}
}

// number picks a source number. Caller holds the lock.
func (t *swarmTracker) number(q trackerCall, sum [32]byte) int {
	if n, ok := t.names[q.ID]; ok && subtle.ConstantTimeCompare(n.Secret, sum[:]) == 1 {
		return n.Serial
	}
	if t.borrowed && q.Serial > 0 && q.Serial < 1<<30 {
		free := true
		for _, p := range t.peers {
			free = free && p.Serial != q.Serial
		}
		if free { // keep the number the sender gave
			t.serial = max(t.serial, q.Serial)
			return q.Serial
		}
	}
	t.serial++
	if t.names != nil {
		t.names[q.ID] = sourceName{t.serial, sum[:]}
		if len(t.names) > 5000 {
			for id, n := range t.names {
				if n.Serial < t.serial-4000 {
					delete(t.names, id)
				}
			}
		}
		if !t.saving && t.path != "" {
			t.saving = true
			time.AfterFunc(time.Second, t.saveNames)
		}
	}
	return t.serial
}
func (t *swarmTracker) saveNames() {
	t.Lock()
	t.saving = false
	path, gone := t.path, t.ended == "revoked"
	b, _ := json.Marshal(sourceFile{t.serial, t.names})
	t.Unlock()
	if !gone {
		writeAtomic(path, b)
	}
}

// helpers lists backup addresses, the most complete people first.
func (t *swarmTracker) helpers() (out []string) {
	if t == nil {
		return
	}
	t.Lock()
	defer t.Unlock()
	var p []*trackedPeer
	for _, x := range t.peers {
		if x.Base != "" && x.Have > 0 && time.Since(x.seen) < trackerExpiry {
			p = append(p, x)
		}
	}
	sort.Slice(p, func(i, j int) bool { return p[i].Have > p[j].Have || p[i].Have == p[j].Have && p[i].Base < p[j].Base })
	for _, x := range p[:min(len(p), 3)] {
		out = append(out, x.Base)
	}
	return
}
func (t *swarmTracker) purge() {
	for id, p := range t.peers {
		if time.Since(p.seen) > trackerExpiry {
			delete(t.peers, id)
		}
	}
}
func (t *swarmTracker) totals() (peers, complete int, fastest swarmPeer) {
	if t == nil {
		return
	}
	t.Lock()
	defer t.Unlock()
	t.purge()
	for _, p := range t.peers {
		peers++
		if p.Have >= t.blocks {
			complete++
		}
		if p.Speed > fastest.Speed {
			fastest = p.swarmPeer
		}
	}
	return
}
func refuseShare(w http.ResponseWriter, reason string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Magis-Share", reason)
	if reason == "stopped" {
		http.Error(w, "Sharing stopped", 423)
		return
	}
	if reason == "expired" {
		http.Error(w, "This link has expired", 410)
		return
	}
	http.Error(w, "Link removed", 410)
}
func (t *swarmTracker) serve(w http.ResponseWriter, r *http.Request, action string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "POST" || r.Header.Get("X-Magis-Direct") != "1" {
		http.Error(w, "Method", 405)
		return
	}
	var q trackerCall
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, signalLimit*2)).Decode(&q) != nil || !validPeerID(q.ID) || len(q.Secret) != 48 || q.Have < 0 || q.Have > t.blocks || len(q.Job) > 50 || !validRates(q.ID, q.Rates) {
		http.Error(w, "Invalid peer", 400)
		return
	}
	if q.Hash != t.hash {
		http.Error(w, "Different version", 409)
		return
	}
	sum := sha256.Sum256([]byte(q.Secret))
	t.Lock()
	if t.ended != "" {
		reason := t.ended
		t.Unlock()
		refuseShare(w, reason)
		return
	}
	t.purge()
	p := t.peers[q.ID]
	if p != nil && subtle.ConstantTimeCompare(p.secret[:], sum[:]) != 1 {
		t.Unlock()
		http.Error(w, "Peer identity in use", 403)
		return
	}
	if p == nil {
		if action != "announce" {
			t.Unlock()
			http.Error(w, "Announce first", 412)
			return
		}
		if len(t.peers) >= trackerPeers {
			t.Unlock()
			http.Error(w, "Swarm full", 503)
			return
		}
		p = &trackedPeer{swarmPeer: swarmPeer{ID: q.ID, Serial: t.number(q, sum)}, secret: sum, wake: make(chan struct{}, 1), limit: rate.NewLimiter(8, 60)}
		t.peers[q.ID] = p
	}
	p.seen = time.Now()
	if !p.limit.Allow() {
		t.Unlock()
		http.Error(w, "Slow down", 429)
		return
	}
	var out trackerReply
	switch action {
	case "announce":
		p.Have, p.job, p.rates = q.Have, q.Job, q.Rates
		p.Base = ""
		if validHelper(q.Base) {
			p.Base = q.Base
		}
		t.refreshRates()
		if q.Have < t.blocks && fastestFirst {
			out.Given = append(bitset(nil), t.given...)
		}
		out.Serial = p.Serial
		for id, x := range t.peers {
			if id != q.ID {
				out.Peers = append(out.Peers, x.swarmPeer)
			}
		}
		mrand.Shuffle(len(out.Peers), func(i, j int) { out.Peers[i], out.Peers[j] = out.Peers[j], out.Peers[i] })
		out.Peers = out.Peers[:min(len(out.Peers), trackerList)]
		t.Unlock()
	case "leave":
		delete(t.peers, q.ID)
		t.Unlock()
	case "signal":
		var to *trackedPeer
		if q.Signal.valid(t.secret) && q.Signal.From == q.ID {
			to = t.peers[q.Signal.To]
		}
		if to == nil || len(to.box) >= trackerMailbox {
			t.Unlock()
			http.Error(w, "Peer unavailable", 404)
			return
		}
		to.box = append(to.box, *q.Signal)
		select {
		case to.wake <- struct{}{}:
		default:
		}
		t.Unlock()
	case "poll":
		t.Unlock()
		hold := time.NewTimer(20 * time.Second)
		defer hold.Stop()
		for waiting := true; waiting; {
			t.Lock()
			out.Signals, p.box = p.box, nil
			reason := t.ended
			t.Unlock()
			if reason != "" {
				refuseShare(w, reason)
				return
			}
			if len(out.Signals) > 0 {
				break
			}
			select {
			case <-p.wake:
			case <-t.end:
			case <-hold.C:
				waiting = false
			case <-r.Context().Done():
				return
			}
		}
		t.Lock()
		p.seen = time.Now()
		t.Unlock()
	default:
		t.Unlock()
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// readJSON decodes a bounded response.
func readJSON(r io.Reader, limit int64, v any) error {
	return json.NewDecoder(io.LimitReader(r, limit)).Decode(v)
}

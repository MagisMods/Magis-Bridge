package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"
)

// Delta rebuilding. Files are cut where their content says so, not at fixed
// positions, so inserted or removed data only affects nearby chunks. The
// receiver cuts its old copy the same way and downloads what it lacks. Every
// finished piece is still checked against the original manifest.
const (
	chunkMin  = 64 << 10
	chunkAvg  = 256 << 10
	chunkMax  = 1 << 20
	chunkFrom = 1 << 20 // smaller files are simply downloaded
	chunkItem = 20      // length and shortened SHA-256
	maskSmall = uint64(1<<20-1) << 40
	maskLarge = uint64(1<<16-1) << 40
)

var gear = func() (g [256]uint64) {
	for i := range g {
		h := sha256.Sum256([]byte("magis-delta-1 " + strconv.Itoa(i)))
		g[i] = binary.LittleEndian.Uint64(h[:])
	}
	return
}()

// cut returns the length of the next chunk. Boundaries are harder to meet
// before the average size and easier after it.
func cut(b []byte) int {
	if len(b) <= chunkMin {
		return len(b)
	}
	b = b[:min(len(b), chunkMax)]
	h, i := uint64(0), chunkMin
	for end := min(len(b), chunkAvg); i < end; i++ {
		if h = h<<1 + gear[b[i]]; h&maskSmall == 0 {
			return i + 1
		}
	}
	for ; i < len(b); i++ {
		if h = h<<1 + gear[b[i]]; h&maskLarge == 0 {
			return i + 1
		}
	}
	return len(b)
}

type chunkID [16]byte

func eachChunk(ctx context.Context, r io.Reader, f func(off int64, size int, id chunkID)) error {
	br := bufio.NewReaderSize(r, 4<<20)
	var off int64
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		b, e := br.Peek(chunkMax)
		if len(b) == 0 {
			if e == io.EOF {
				return nil
			}
			return e
		}
		if e != nil && e != io.EOF {
			return e
		}
		n := cut(b)
		sum := sha256.Sum256(b[:n])
		f(off, n, chunkID(sum[:16]))
		br.Discard(n)
		off += int64(n)
	}
}

// chunkServer answers with the chunk list of one shared file. Lists are made
// on request, one at a time, and kept while the share runs.
type chunkServer struct {
	sync.Mutex
	lists map[int][]byte
	busy  map[int]bool
	bytes int
}

var chunking = make(chan struct{}, 1)

func (s *chunkServer) serve(w http.ResponseWriter, r *http.Request, i int, path string, info os.FileInfo) {
	s.Lock()
	defer s.Unlock()
	if b, ok := s.lists[i]; ok {
		w.Header().Set("Content-Type", "application/octet-stream")
		if b == nil {
			http.Error(w, "Unavailable", 409)
			return
		}
		w.Write(b)
		return
	}
	if s.busy == nil {
		s.busy, s.lists = map[int]bool{}, map[int][]byte{}
	}
	if !s.busy[i] {
		if len(s.busy) >= 64 || s.bytes > 64<<20 {
			http.Error(w, "Busy", 503)
			return
		}
		s.busy[i] = true
		go func() {
			chunking <- struct{}{}
			defer func() { <-chunking }()
			var out []byte
			f, e := os.Open(path)
			if e == nil {
				if !unchanged(f, info) {
					e = fmt.Errorf("changed")
				} else {
					e = eachChunk(context.Background(), f, func(_ int64, n int, id chunkID) {
						out = binary.LittleEndian.AppendUint32(out, uint32(n))
						out = append(out, id[:]...)
					})
				}
				if !unchanged(f, info) {
					e = fmt.Errorf("changed")
				}
				f.Close()
			}
			s.Lock()
			defer s.Unlock()
			delete(s.busy, i)
			if e != nil {
				out = nil
			}
			s.lists[i] = out
			s.bytes += len(out)
		}()
	}
	w.WriteHeader(http.StatusAccepted)
}

type remoteChunk struct {
	off  int64 // position inside the file
	size int
	id   chunkID
}
type fileDelta struct {
	chunks []remoteChunk
	local  map[chunkID]int64
	ok     bool
}

// delta rebuilds pieces from an older copy plus small downloads.
type delta struct {
	lib   *library
	get   func(string) (*http.Response, error)
	fetch func(ctx context.Context, start, end int64, b []byte) error // end is inclusive
	files map[int]*fileDelta
	saved int64
}

func newDelta(l *library, data *http.Client, base, job string, size int64) *delta {
	return &delta{lib: l, files: map[int]*fileDelta{}, get: func(p string) (*http.Response, error) {
		r, e := http.NewRequest("GET", base+p, nil)
		if e != nil {
			return nil, e
		}
		return swarmClient().Do(r)
	}, fetch: func(ctx context.Context, start, end int64, b []byte) error {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		idle := time.AfterFunc(idleTimeout, cancel)
		defer idle.Stop()
		tm := &timings{touch: func() { idle.Reset(idleTimeout) }}
		r, e := http.NewRequestWithContext(context.WithValue(ctx, timingsKey{}, tm), "GET", base+"data", nil)
		if e != nil {
			return e
		}
		r.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		r.Header.Set("Accept-Encoding", "identity")
		r.Header.Set("X-Magis-Job", job)
		res, e := data.Do(r)
		if e != nil {
			return e
		}
		defer res.Body.Close()
		if res.StatusCode != 206 || res.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", start, end, size) {
			return fmt.Errorf("unexpected range")
		}
		if _, counted := res.Body.(*rtcBody); counted {
			_, e = io.ReadFull(res.Body, b)
		} else {
			_, e = io.ReadFull(pacedBody{res.Body, ctx, tm.touch}, b)
		}
		return e
	}}
}

// parseChunks checks that a list covers the file exactly.
func parseChunks(b []byte, size int64) ([]remoteChunk, bool) {
	if len(b)%chunkItem != 0 {
		return nil, false
	}
	out := make([]remoteChunk, 0, len(b)/chunkItem)
	var off int64
	for ; len(b) > 0; b = b[chunkItem:] {
		n := binary.LittleEndian.Uint32(b)
		if n == 0 || n > chunkMax || off+int64(n) > size {
			return nil, false
		}
		out = append(out, remoteChunk{off, int(n), chunkID(b[4:20])})
		off += int64(n)
	}
	return out, off == size
}

// file compares one changed file with the local copy, the first time a piece
// of it is needed.
func (d *delta) file(ctx context.Context, i int) *fileDelta {
	if f := d.files[i]; f != nil {
		return f
	}
	f := &fileDelta{}
	d.files[i] = f
	p := d.lib.parts[i]
	name := d.lib.local(p.Name)
	info, e := d.lib.root.Lstat(name)
	if p.Name == "" || p.End-p.Start < chunkFrom || e != nil || !info.Mode().IsRegular() || info.Size() < chunkFrom {
		return f
	}
	var list []byte
	for wait := 200 * time.Millisecond; list == nil; wait = min(2*time.Second, wait*2) {
		res, e := d.get("chunks/" + strconv.Itoa(i))
		if e != nil {
			return f
		}
		if res.StatusCode == 200 {
			list, e = readAllLimit(res.Body, 96<<20)
		}
		res.Body.Close()
		if e != nil || res.StatusCode != 200 && res.StatusCode != 202 {
			return f
		}
		if list == nil {
			select {
			case <-ctx.Done():
				return f
			case <-time.After(wait):
			}
		}
	}
	var ok bool
	if f.chunks, ok = parseChunks(list, p.End-p.Start); !ok {
		return f
	}
	wanted := make(map[chunkID]bool, len(f.chunks))
	for _, c := range f.chunks {
		wanted[c.id] = true
	}
	file, e := d.lib.root.Open(name)
	if e != nil {
		return f
	}
	defer file.Close()
	f.local = map[chunkID]int64{}
	e = eachChunk(ctx, file, func(off int64, _ int, id chunkID) {
		if wanted[id] {
			f.local[id] = off
		}
	})
	var have int64
	for _, c := range f.chunks {
		if _, ok := f.local[c.id]; ok {
			have += int64(c.size)
		}
	}
	f.ok = e == nil && have*10 > p.End-p.Start
	writeLog("DELTA", p.Name, fmt.Sprintf("%.1f%% of the new file found in the old copy", float64(have)*100/float64(p.End-p.Start)))
	return f
}

type span struct{ from, to int }

// rebuild fills one piece. It reports how much had to be downloaded, or false
// if a normal download is the better choice.
func (d *delta) rebuild(ctx context.Context, off int64, b []byte, hash string) (bool, int64) {
	if d == nil {
		return false, 0
	}
	l := d.lib
	var missing []span
	need := func(from, to int) {
		// Join nearby gaps; tiny separate requests cost more than they save.
		if n := len(missing); n > 0 && from-missing[n-1].to < 32<<10 {
			missing[n-1].to = to
			return
		}
		missing = append(missing, span{from, to})
	}
	useful := false
	end := off + int64(len(b))
	for j := sort.Search(len(l.parts), func(i int) bool { return l.parts[i].End > off }); j < len(l.parts) && l.parts[j].Start < end; j++ {
		p := l.parts[j]
		from, to := max(off, p.Start), min(end, p.End)
		if from >= to {
			continue
		}
		out := b[from-off : to-off]
		if p.Name == "" {
			copy(out, p.Data[from-p.Start:])
			continue
		}
		f := d.file(ctx, j)
		if ctx.Err() != nil {
			return false, 0
		}
		if !f.ok {
			need(int(from-off), int(to-off))
			continue
		}
		file, e := l.root.Open(l.local(p.Name))
		if e != nil {
			return false, 0
		}
		a, z := from-p.Start, to-p.Start
		for k := sort.Search(len(f.chunks), func(i int) bool { return f.chunks[i].off+int64(f.chunks[i].size) > a }); k < len(f.chunks) && f.chunks[k].off < z; k++ {
			c := f.chunks[k]
			x, y := max(a, c.off), min(z, c.off+int64(c.size))
			at, ok := f.local[c.id]
			if ok {
				_, e = file.ReadAt(b[x+p.Start-off:y+p.Start-off], at+x-c.off)
				ok = e == nil
			}
			if ok {
				useful = true
			} else {
				need(int(x+p.Start-off), int(y+p.Start-off))
			}
		}
		file.Close()
	}
	var total int64
	for _, s := range missing {
		total += int64(s.to - s.from)
	}
	if !useful || total*10 > int64(len(b))*7 || len(missing) > 24 {
		return false, 0
	}
	for _, s := range missing {
		if e := d.fetch(ctx, off+int64(s.from), off+int64(s.to)-1, b[s.from:s.to]); e != nil {
			return false, 0
		}
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != hash {
		return false, total // a copy changed while in use; download normally
	}
	d.saved += int64(len(b)) - total
	return true, total
}

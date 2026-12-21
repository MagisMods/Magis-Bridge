package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math/bits"
	"os"
	"sync"
	"time"
)

func (m *nativeMeta) length(i int) int {
	return int(min(int64(chunkSize), m.Size-int64(i)*chunkSize))
}
func (m *nativeMeta) matches(i int, b []byte) bool {
	return len(b) == m.length(i) && fmt.Sprintf("%x", sha256.Sum256(b)) == m.Blocks[i]
}

type bitset []byte

func newBits(n int) bitset { return make(bitset, (n+7)/8) }
func (b bitset) has(i int) bool {
	return i >= 0 && i/8 < len(b) && b[i/8]&(1<<(i%8)) != 0
}
func (b bitset) count() (n int) {
	for _, v := range b {
		n += bits.OnesCount8(v)
	}
	return
}

// valid rejects the wrong length and set bits past the last block.
func (b bitset) valid(n int) bool {
	return len(b) == (n+7)/8 && (n%8 == 0 || b[len(b)-1]>>(n%8) == 0)
}

// blockStore records which verified pieces are available locally. Pieces are
// hashed again each time they are served, so later disk changes never spread.
type blockStore struct {
	m *nativeMeta
	sync.Mutex
	have    bitset
	count   int
	bytes   int64
	version uint64
	reader  sync.RWMutex
	read    func(i int, b []byte) error
}

func newStore(m *nativeMeta, read func(int, []byte) error) *blockStore {
	return &blockStore{m: m, have: newBits(len(m.Blocks)), version: 1, read: read}
}
func fileReader(f *os.File) func(int, []byte) error {
	return func(i int, b []byte) error {
		_, e := f.ReadAt(b, int64(i)*chunkSize)
		return e
	}
}
func (s *blockStore) set(i int, on bool) {
	s.Lock()
	defer s.Unlock()
	if s.have.has(i) == on {
		return
	}
	s.have[i/8] ^= 1 << (i % 8)
	s.version++
	if on {
		s.count++
		s.bytes += int64(s.m.length(i))
	} else {
		s.count--
		s.bytes -= int64(s.m.length(i))
	}
}
func (s *blockStore) has(i int) bool { s.Lock(); defer s.Unlock(); return s.have.has(i) }
func (s *blockStore) snapshot() (bitset, int, int64, uint64) {
	s.Lock()
	defer s.Unlock()
	return append(bitset(nil), s.have...), s.count, s.bytes, s.version
}
func (s *blockStore) complete() bool {
	s.Lock()
	defer s.Unlock()
	return s.count == len(s.m.Blocks)
}

// swap changes the backing file after readers finish. nil pauses serving.
func (s *blockStore) swap(read func(int, []byte) error) {
	s.reader.Lock()
	s.read = read
	s.reader.Unlock()
}

// verified reads a piece only if it still matches the manifest.
func (s *blockStore) verified(i int, b []byte) error {
	if !s.has(i) {
		return fmt.Errorf("piece unavailable")
	}
	s.reader.RLock()
	defer s.reader.RUnlock()
	if s.read == nil {
		return fmt.Errorf("piece temporarily unavailable")
	}
	if e := s.read(i, b); e != nil || !s.m.matches(i, b) {
		s.set(i, false)
		writeLog("ERROR", s.m.Name, fmt.Sprintf("Local piece %d no longer matches the manifest and was withdrawn", i+1))
		return fmt.Errorf("local piece changed")
	}
	return nil
}

// recheck hashes local data and keeps only pieces that match.
func (s *blockStore) recheck(ctx context.Context, limit int, progress func(done int)) error {
	b := make([]byte, chunkSize)
	for i := 0; i < limit; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p := b[:s.m.length(i)]
		s.reader.RLock()
		ok := s.read != nil && s.read(i, p) == nil && s.m.matches(i, p)
		s.reader.RUnlock()
		s.set(i, ok)
		if progress != nil {
			progress(i + 1)
		}
	}
	return ctx.Err()
}

// checkpoint is saved beside the partial file. It only lists pieces that were
// verified, written and flushed to disk before the checkpoint was replaced.
type checkpoint struct {
	Version int
	Hash    string
	Size    int64
	Have    bitset
}

func checkpointPath(partial string) string { return partial + ".map" }
func saveCheckpoint(partial string, f *os.File, s *blockStore) error {
	have, _, _, _ := s.snapshot()
	if e := f.Sync(); e != nil {
		return e
	}
	b, e := json.Marshal(checkpoint{1, s.m.Hash, s.m.Size, have})
	if e != nil {
		return e
	}
	return writeAtomic(checkpointPath(partial), b)
}

// loadCheckpoint ignores a damaged, stale or oversized checkpoint. The caller
// then rehashes the partial file in full.
func loadCheckpoint(partial string, size int64, m *nativeMeta) (bitset, bool) {
	path := checkpointPath(partial)
	i, e := os.Lstat(path)
	if e != nil || !i.Mode().IsRegular() || i.Size() > 1<<20 {
		return nil, false
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, false
	}
	defer f.Close()
	var c checkpoint
	if json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&c) != nil || c.Version != 1 || c.Hash != m.Hash || c.Size != m.Size || !c.Have.valid(len(m.Blocks)) {
		return nil, false
	}
	for i := range m.Blocks {
		if c.Have.has(i) && int64(i)*chunkSize+int64(m.length(i)) > size {
			return nil, false
		}
	}
	return c.Have, true
}

// missingBytes reports how much a resumed download still has to write.
func missingBytes(m *nativeMeta, have bitset) int64 {
	var n int64
	for i := range m.Blocks {
		if !have.has(i) {
			n += int64(m.length(i))
		}
	}
	return n
}

const checkpointPeriod = 5 * time.Second

package torrent

import (
	"crypto/sha1"
	"errors"
	"io"
	"os"
	"path"
	"sync"
)

// Storage maps pieces to files. Every path is opened below one folder, so a
// torrent can never read or write anywhere else, also not through links.
type Storage struct {
	t        *Info
	root     *os.Root
	writable bool
	mu       sync.Mutex
	open     map[int]*os.File
}

const maxOpen = 64

func OpenStorage(t *Info, dir string, writable bool) (*Storage, error) {
	if writable {
		if e := os.MkdirAll(dir, 0700); e != nil {
			return nil, e
		}
	}
	r, e := os.OpenRoot(dir)
	if e != nil {
		return nil, e
	}
	return &Storage{t: t, root: r, writable: writable, open: map[int]*os.File{}}, nil
}
func (s *Storage) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var first error
	for i, f := range s.open {
		if e := f.Close(); first == nil {
			first = e
		}
		delete(s.open, i)
	}
	if e := s.root.Close(); first == nil {
		first = e
	}
	return first
}
func (s *Storage) name(i int) string {
	return path.Join(append([]string{s.t.Name}, s.t.Files[i].Path...)...)
}

// file returns an open file. Caller holds mu.
func (s *Storage) file(i int) (*os.File, error) {
	if f := s.open[i]; f != nil {
		return f, nil
	}
	if len(s.open) >= maxOpen {
		for k, f := range s.open {
			f.Close()
			delete(s.open, k)
			break
		}
	}
	name := s.name(i)
	if !s.writable {
		f, e := s.root.Open(name)
		if e == nil {
			s.open[i] = f
		}
		return f, e
	}
	if dir := path.Dir(name); dir != "." {
		if e := s.root.MkdirAll(dir, 0700); e != nil {
			return nil, e
		}
	}
	f, e := s.root.OpenFile(name, os.O_RDWR|os.O_CREATE, 0600)
	if e == nil {
		s.open[i] = f
	}
	return f, e
}

// each walks the file ranges covered by b at offset off.
func (s *Storage) each(off int64, b []byte, do func(f *os.File, at int64, b []byte) error) error {
	if off < 0 || off+int64(len(b)) > s.t.Length {
		return errors.New("outside the torrent")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	lo, hi := 0, len(s.t.Files) // first file that ends after off
	for lo < hi {
		if m := (lo + hi) / 2; s.t.Files[m].Offset+s.t.Files[m].Length > off {
			hi = m
		} else {
			lo = m + 1
		}
	}
	for i := lo; len(b) > 0; i++ {
		x := s.t.Files[i]
		n := min(int64(len(b)), x.Offset+x.Length-off)
		if n > 0 {
			if x.Pad {
				if e := do(nil, 0, b[:n]); e != nil {
					return e
				}
			} else {
				f, e := s.file(i)
				if e == nil {
					e = do(f, off-x.Offset, b[:n])
				}
				if e != nil {
					return e
				}
			}
		}
		off += n
		b = b[n:]
	}
	return nil
}
func (s *Storage) ReadAt(b []byte, off int64) error {
	return s.each(off, b, func(f *os.File, at int64, b []byte) error {
		if f == nil {
			clear(b)
			return nil
		}
		_, e := f.ReadAt(b, at)
		if e == io.EOF {
			e = io.ErrUnexpectedEOF
		}
		return e
	})
}

// Verify reports whether piece i on disk is complete and correct.
func (s *Storage) Verify(i int) bool {
	b := make([]byte, s.t.PieceSize(i))
	return s.ReadAt(b, int64(i)*s.t.PieceLength) == nil && sha1.Sum(b) == [20]byte(s.t.Pieces[i])
}

// Write stores one piece, and only if its hash is right.
func (s *Storage) Write(i int, b []byte) error {
	if i < 0 || i >= len(s.t.Pieces) || int64(len(b)) != s.t.PieceSize(i) || sha1.Sum(b) != [20]byte(s.t.Pieces[i]) {
		return errors.New("piece failed its check")
	}
	return s.each(int64(i)*s.t.PieceLength, b, func(f *os.File, at int64, b []byte) error {
		if f == nil {
			return nil
		}
		_, e := f.WriteAt(b, at)
		return e
	})
}

// Finish creates empty files, which no piece covers.
func (s *Storage) Finish() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, f := range s.t.Files {
		if f.Length == 0 && !f.Pad {
			if _, e := s.file(i); e != nil {
				return e
			}
		}
	}
	return nil
}

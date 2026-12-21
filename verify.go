package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"github.com/klauspost/compress/zstd"
	"io"
	"os"
	"path/filepath"
)

type record struct {
	name string
	sum  []byte
	dir  bool
}

func verify(path string, fast bool, records []record, stop chan struct{}) error {
	mu.Lock()
	s.Status = "Verifying contents"
	s.Done = 0
	mu.Unlock()
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	var decoder *zstd.Decoder
	var tr *tar.Reader
	var zr *zip.Reader
	if fast {
		d, e := zstd.NewReader(f, zstd.WithDecoderConcurrency(2))
		if e != nil {
			return e
		}
		defer d.Close()
		tr = tar.NewReader(d)
		decoder = d
	} else {
		i, e := f.Stat()
		if e != nil {
			return e
		}
		zr, e = zip.NewReader(f, i.Size())
		if e != nil {
			return e
		}
		if len(zr.File) != len(records) {
			return fmt.Errorf("Wrong file count")
		}
	}
	buf := make([]byte, 1<<20)
	for j, v := range records {
		var r io.Reader
		var closer io.Closer
		if fast {
			h, e := tr.Next()
			if e != nil {
				return e
			}
			if h.Name != v.name || h.FileInfo().IsDir() != v.dir {
				return fmt.Errorf("Header mismatch for %s", v.name)
			}
			r = tr
		} else {
			item := zr.File[j]
			if item.Name != v.name || item.FileInfo().IsDir() != v.dir {
				return fmt.Errorf("Header mismatch for %s", v.name)
			}
			x, e := item.Open()
			if e != nil {
				return e
			}
			r = x
			closer = x
		}
		hash := sha256.New()
		for {
			select {
			case <-stop:
				return fmt.Errorf("Canceled")
			default:
			}
			n, e := r.Read(buf)
			if n > 0 {
				hash.Write(buf[:n])
				mu.Lock()
				s.Done += int64(n)
				mu.Unlock()
			}
			if e == io.EOF {
				break
			}
			if e != nil {
				return e
			}
		}
		if closer != nil {
			closer.Close()
		}
		if !bytes.Equal(hash.Sum(nil), v.sum) {
			return fmt.Errorf("SHA-256 mismatch for %s", v.name)
		}
	}
	if fast {
		if _, e := tr.Next(); e != io.EOF {
			return fmt.Errorf("Invalid archive ending")
		}
		if n, e := io.Copy(io.Discard, decoder); e != nil || n != 0 {
			return fmt.Errorf("Zstandard checksum or length error")
		}
	}
	return nil
}

var blockHashes []string

func digest(path string, stop chan struct{}) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	i, e := f.Stat()
	if e != nil {
		return "", e
	}
	mu.Lock()
	s.Status = "Checking archive SHA-256"
	s.Done = 0
	s.Total = i.Size()
	mu.Unlock()
	h := sha256.New()
	buf := make([]byte, 8<<20)
	var blocks []string
	for {
		select {
		case <-stop:
			return "", fmt.Errorf("Canceled")
		default:
		}
		n, e := io.ReadFull(f, buf)
		if n > 0 {
			h.Write(buf[:n])
			blocks = append(blocks, fmt.Sprintf("%x", sha256.Sum256(buf[:n])))
			mu.Lock()
			s.Done += int64(n)
			mu.Unlock()
		}
		if e == io.EOF || e == io.ErrUnexpectedEOF {
			break
		}
		if e != nil {
			return "", e
		}
	}
	j, e := os.Stat(path)
	if e != nil || !os.SameFile(i, j) || i.Size() != j.Size() || !i.ModTime().Equal(j.ModTime()) {
		return "", fmt.Errorf("File changed: %s", filepath.Base(path))
	}
	mu.Lock()
	blockHashes = blocks
	mu.Unlock()
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

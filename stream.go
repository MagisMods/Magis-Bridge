package main

import (
	"archive/zip"
	"crypto/sha256"
	"fmt"
	"hash"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const chunkSize = 8 << 20

type extent struct {
	start, end int64
	data       []byte
	path       string
	info       os.FileInfo
}
type member struct {
	Name   string
	Dir    bool
	Size   int64
	Hashes []string
	source extent
}
type virtualZip struct {
	files        []member
	parts        []extent
	size         int64
	whole, block hash.Hash
	blocks       []string
	active       *extent
	used         int
	modified     time.Time
	slots        chan struct{}
}

func (v *virtualZip) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	if v.active == nil {
		if len(v.parts) == 0 || v.parts[len(v.parts)-1].path != "" {
			v.parts = append(v.parts, extent{start: v.size})
		}
		part := &v.parts[len(v.parts)-1]
		part.data = append(part.data, p...)
		part.end = v.size + int64(n)
	} else {
		v.active.end += int64(n)
	}
	v.size += int64(n)
	if len(p) >= 256<<10 {
		done := make(chan struct{})
		go func(data []byte) { v.whole.Write(data); close(done) }(p)
		defer func() { <-done }()
	} else {
		v.whole.Write(p)
	}
	for len(p) > 0 {
		k := min(len(p), chunkSize-v.used)
		v.block.Write(p[:k])
		p = p[k:]
		v.used += k
		if v.used == chunkSize {
			v.finishBlock()
		}
	}
	return n, nil
}
func (v *virtualZip) finishBlock() {
	v.blocks = append(v.blocks, fmt.Sprintf("%x", v.block.Sum(nil)))
	v.block.Reset()
	v.used = 0
}
func prepareFolder(root string, stop chan struct{}) (*virtualZip, error) {
	root, e := filepath.Abs(root)
	if e != nil {
		return nil, e
	}
	if filepath.Dir(root) == root {
		return nil, fmt.Errorf("Choose a folder inside the drive")
	}
	var list []extent
	var total int64
	e = filepath.Walk(root, func(path string, i os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		select {
		case <-stop:
			return fmt.Errorf("Canceled")
		default:
		}
		if !i.IsDir() && !i.Mode().IsRegular() {
			return fmt.Errorf("Remove this link or special file before sending %s", path)
		}
		if !i.IsDir() {
			total += i.Size()
		}
		list = append(list, extent{path: path, info: i})
		return nil
	})
	if e != nil {
		return nil, e
	}
	mu.Lock()
	s.Total = total
	s.Status = "Checking your files"
	mu.Unlock()
	v := &virtualZip{whole: sha256.New(), block: sha256.New(), modified: time.Now(), slots: make(chan struct{}, 6)}
	z := zip.NewWriter(v)
	buf := make([]byte, chunkSize)
	for _, entry := range list {
		select {
		case <-stop:
			return nil, fmt.Errorf("Canceled")
		default:
		}
		h, e := zip.FileInfoHeader(entry.info)
		if e != nil {
			return nil, e
		}
		name, e := filepath.Rel(filepath.Dir(root), entry.path)
		if e != nil {
			return nil, e
		}
		h.Name = filepath.ToSlash(name)
		if strings.Contains(h.Name, "\\") {
			return nil, fmt.Errorf("Unsupported file name")
		}
		if entry.info.IsDir() {
			h.Name += "/"
		}
		item := member{Name: strings.TrimSuffix(h.Name, "/"), Dir: entry.info.IsDir(), source: entry}
		if item.Dir {
			v.files = append(v.files, item)
		} else {
			item.Size = entry.info.Size()
		}
		h.Method = zip.Store
		w, e := z.CreateHeader(h)
		if e != nil {
			return nil, e
		}
		if entry.info.IsDir() {
			continue
		}
		if e = z.Flush(); e != nil {
			return nil, e
		}
		entry.start = v.size
		entry.end = v.size
		v.active = &entry
		e = func() error {
			f, e := os.Open(entry.path)
			if e != nil {
				return e
			}
			defer f.Close()
			if !unchanged(f, entry.info) {
				return fmt.Errorf("File changed. Choose it again. %s", entry.path)
			}
			for {
				select {
				case <-stop:
					return fmt.Errorf("Canceled")
				default:
				}
				n, r := io.ReadFull(f, buf)
				if n > 0 {
					var sum [32]byte
					if n >= 256<<10 {
						done := make(chan struct{})
						go func() { sum = sha256.Sum256(buf[:n]); close(done) }()
						_, e = w.Write(buf[:n])
						<-done
					} else {
						sum = sha256.Sum256(buf[:n])
						_, e = w.Write(buf[:n])
					}
					if e != nil {
						return e
					}
					item.Hashes = append(item.Hashes, fmt.Sprintf("%x", sum))
					mu.Lock()
					s.Done += int64(n)
					mu.Unlock()
				}
				if r == io.EOF || r == io.ErrUnexpectedEOF {
					break
				}
				if r != nil {
					return r
				}
			}
			if !unchanged(f, entry.info) {
				return fmt.Errorf("File changed during scan. %s", entry.path)
			}
			return z.Flush()
		}()
		if e != nil {
			return nil, e
		}
		v.files = append(v.files, item)
		v.active = nil
		if entry.end-entry.start != entry.info.Size() {
			return nil, fmt.Errorf("File size changed. Try again")
		}
		if entry.end > entry.start {
			v.parts = append(v.parts, entry)
		}
	}
	if e = z.Close(); e != nil {
		return nil, e
	}
	if v.used > 0 {
		v.finishBlock()
	}
	return v, nil
}
func unchanged(f *os.File, i os.FileInfo) bool {
	j, e := f.Stat()
	return e == nil && os.SameFile(i, j) && i.ModTime().Equal(j.ModTime()) && i.Size() == j.Size()
}

type zipSource struct {
	v     *virtualZip
	cache []byte
	index int
}

func (z *zipSource) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("Invalid offset")
	}
	n := 0
	for len(p) > 0 {
		if off >= z.v.size {
			return n, io.EOF
		}
		idx := int(off / chunkSize)
		if z.cache == nil || idx != z.index {
			data, e := z.v.readBlock(idx)
			if e != nil {
				return n, e
			}
			z.cache = data
			z.index = idx
		}
		k := copy(p, z.cache[off%chunkSize:])
		p = p[k:]
		n += k
		off += int64(k)
	}
	return n, nil
}
func (v *virtualZip) readBlock(idx int) ([]byte, error) {
	off := int64(idx) * chunkSize
	b := make([]byte, min(int64(chunkSize), v.size-off))
	p := b
	for j := sort.Search(len(v.parts), func(j int) bool { return v.parts[j].end > off }); len(p) > 0; j++ {
		a := v.parts[j]
		k := min(int64(len(p)), a.end-off)
		if a.path == "" {
			copy(p[:k], a.data[off-a.start:])
		} else {
			f, e := os.Open(a.path)
			if e != nil {
				return nil, e
			}
			if !unchanged(f, a.info) {
				f.Close()
				return nil, fmt.Errorf("Source changed")
			}
			_, e = f.ReadAt(p[:k], off-a.start)
			f.Close()
			if e != nil {
				return nil, e
			}
		}
		off += k
		p = p[k:]
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != v.blocks[idx] {
		return nil, fmt.Errorf("Source checksum changed")
	}
	return b, nil
}
func (v *virtualZip) serve(w http.ResponseWriter, r *http.Request, name string) {
	select {
	case v.slots <- struct{}{}:
		defer func() { <-v.slots }()
	case <-r.Context().Done():
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Type", "application/octet-stream")
	if adaptive(w, r, &zipSource{v: v}, v.size) {
		return
	}
	http.ServeContent(meter{w}, r, "data", v.modified, io.NewSectionReader(&zipSource{v: v}, 0, v.size))
}

var transferBuffers = sync.Pool{New: func() any { b := make([]byte, chunkSize); return &b }}

type originalReader struct {
	buffer *[]byte
	file   *os.File
	item   member
	cached []byte
	index  int
}

func (o *originalReader) ReadAt(p []byte, off int64) (int, error) {
	n := 0
	for len(p) > 0 {
		if off >= o.item.Size {
			return n, io.EOF
		}
		idx := int(off / chunkSize)
		if o.cached == nil || idx != o.index {
			start := int64(idx) * chunkSize
			length := min(int64(chunkSize), o.item.Size-start)
			var data []byte
			if o.item.Size >= chunkSize {
				if o.buffer == nil {
					o.buffer = transferBuffers.Get().(*[]byte)
				}
				data = (*o.buffer)[:length]
			} else {
				data = make([]byte, length)
			}
			if _, e := o.file.ReadAt(data, start); e != nil {
				return n, e
			}
			if fmt.Sprintf("%x", sha256.Sum256(data)) != o.item.Hashes[idx] {
				return n, fmt.Errorf("Changed data")
			}
			o.cached = data
			o.index = idx
		}
		k := copy(p, o.cached[off%chunkSize:])
		n += k
		off += int64(k)
		p = p[k:]
	}
	return n, nil
}
func (v *virtualZip) serveOriginal(w http.ResponseWriter, r *http.Request, item member) {
	select {
	case v.slots <- struct{}{}:
		defer func() { <-v.slots }()
	case <-r.Context().Done():
		return
	}
	f, e := os.Open(item.source.path)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	if !unchanged(f, item.source.info) {
		http.Error(w, "File changed", 409)
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(item.Name)}))
	w.Header().Set("Content-Type", "application/octet-stream")
	reader := &originalReader{file: f, item: item}
	defer func() {
		if reader.buffer != nil {
			transferBuffers.Put(reader.buffer)
		}
	}()
	if adaptive(w, r, reader, item.Size) {
		return
	}
	http.ServeContent(meter{w}, r, "data", item.source.info.ModTime(), io.NewSectionReader(reader, 0, item.Size))
}

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// A scan record lets a share resume without hashing everything again. It is
// used only if every file's size and modified time still match and no file was
// added or removed. Each piece is still hashed whenever it is sent.
type scanFile struct {
	Name     string
	Dir      bool
	Size     int64
	Modified int64
	Hashes   []string
}
type scanPart struct {
	Start, End int64
	Data       []byte
	File       int // index in Files, or -1 for archive structure
}
type scanRecord struct {
	Version  int
	Hash     string
	Size     int64
	Modified int64
	Blocks   []string
	Files    []scanFile
	Parts    []scanPart
}

func scanPath(key string) string { return filepath.Join(checkpointDir, key+".scan") }
func saveScan(key, source, hash string, info os.FileInfo, v *virtualZip, blocks []string) {
	if checkpointDir == "" {
		return
	}
	r := scanRecord{Version: 1, Hash: hash, Size: info.Size(), Modified: info.ModTime().UnixNano(), Blocks: blocks}
	if v != nil {
		r.Size, r.Modified, r.Blocks = v.size, v.modified.UnixNano(), v.blocks
		at := map[string]int{}
		for i, x := range v.files {
			rel, e := filepath.Rel(source, x.source.path)
			if e != nil {
				return
			}
			at[x.source.path] = i
			r.Files = append(r.Files, scanFile{filepath.ToSlash(rel), x.Dir, x.source.info.Size(), x.source.info.ModTime().UnixNano(), x.Hashes})
		}
		for _, p := range v.parts {
			i := -1
			if p.path != "" {
				i = at[p.path]
			}
			r.Parts = append(r.Parts, scanPart{p.start, p.end, p.data, i})
		}
	}
	b, e := json.Marshal(r)
	if e == nil {
		b, e = protect(b, true)
	}
	if e == nil {
		writeAtomic(scanPath(key), b)
	}
}

// quickScan rebuilds a share from its record, or fails so the caller can run
// the full check.
func quickScan(p savedShare, stop chan struct{}) (info os.FileInfo, v *virtualZip, blocks []string, e error) {
	stale := fmt.Errorf("Files changed since the last check")
	b, e := os.ReadFile(scanPath(p.Key))
	if e == nil {
		b, e = protect(b, false)
	}
	var r scanRecord
	if e != nil || json.Unmarshal(b, &r) != nil || r.Version != 1 || r.Hash != p.Hash || r.Size < 0 || int64(len(r.Blocks)) != (r.Size+chunkSize-1)/chunkSize {
		return nil, nil, nil, stale
	}
	info, e = os.Stat(p.Source)
	if e != nil || info.IsDir() != p.Virtual {
		return nil, nil, nil, stale
	}
	if !p.Virtual {
		if info.Size() != r.Size || info.ModTime().UnixNano() != r.Modified {
			return nil, nil, nil, stale
		}
		return info, nil, r.Blocks, nil
	}
	v = &virtualZip{size: r.Size, blocks: r.Blocks, modified: time.Unix(0, r.Modified), slots: make(chan struct{}, 6)}
	i := 0
	e = filepath.Walk(p.Source, func(path string, x os.FileInfo, e error) error {
		select {
		case <-stop:
			return fmt.Errorf("Canceled")
		default:
		}
		if e != nil || i >= len(r.Files) {
			return stale
		}
		f := r.Files[i]
		i++
		rel, e := filepath.Rel(p.Source, path)
		if e != nil || filepath.ToSlash(rel) != f.Name || x.IsDir() != f.Dir || !f.Dir && (!x.Mode().IsRegular() || x.Size() != f.Size || int64(len(f.Hashes)) != (f.Size+chunkSize-1)/chunkSize) || x.ModTime().UnixNano() != f.Modified {
			return stale
		}
		name := filepath.Base(p.Source)
		if f.Name != "." {
			name += "/" + f.Name
		}
		m := member{Name: name, Dir: f.Dir, Hashes: f.Hashes, source: extent{path: path, info: x}}
		if !f.Dir {
			m.Size = f.Size
		}
		v.files = append(v.files, m)
		return nil
	})
	if e != nil {
		return nil, nil, nil, e
	}
	if i != len(r.Files) || i == 0 {
		return nil, nil, nil, stale
	}
	var pos int64
	for _, q := range r.Parts {
		if q.Start != pos || q.End < q.Start || q.File >= len(v.files) || q.File < 0 && int64(len(q.Data)) != q.End-q.Start {
			return nil, nil, nil, stale
		}
		x := extent{start: q.Start, end: q.End, data: q.Data}
		if q.File >= 0 {
			x.path, x.info = v.files[q.File].source.path, v.files[q.File].source.info
			v.files[q.File].source.start, v.files[q.File].source.end = q.Start, q.End
		}
		v.parts = append(v.parts, x)
		pos = q.End
	}
	if pos != r.Size {
		return nil, nil, nil, stale
	}
	return info, v, nil, nil
}

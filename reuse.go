package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

type segment struct {
	Start, End int64
	Name       string
	Data       []byte
}

func layout(v *virtualZip, name string, size int64) []segment {
	if v == nil {
		return []segment{{0, size, name, nil}}
	}
	var result []segment
	root := v.files[0].source.path
	for _, part := range v.parts {
		name := ""
		if part.path != "" {
			p, e := filepath.Rel(root, part.path)
			if e != nil {
				return nil
			}
			name = filepath.ToSlash(p)
		}
		result = append(result, segment{part.start, part.end, name, part.data})
	}
	return result
}

type library struct {
	root  *os.Root
	parts []segment
	names map[string]string // files that were renamed or moved in the old copy
}

func loadLibrary(dir string, size int64, get func(string) (*http.Response, error)) (*library, error) {
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, e
	}
	ok := false
	defer func() {
		if !ok {
			root.Close()
		}
	}()
	resp, e := get("layout")
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	var parts []segment
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&parts) != nil {
		return nil, fmt.Errorf("Reuse map unavailable. Clear the game folder to download normally.")
	}
	var pos int64
	for _, p := range parts {
		if p.Start != pos || p.End < p.Start || p.End > size {
			return nil, fmt.Errorf("Invalid layout")
		}
		if p.Name == "" {
			if int64(len(p.Data)) != p.End-p.Start {
				return nil, fmt.Errorf("Invalid metadata")
			}
		} else if safeRelative(p.Name) != nil && p.Name != "." || !filepath.IsLocal(filepath.FromSlash(p.Name)) || strings.ContainsAny(p.Name, ":\\") || len(p.Data) > 0 {
			return nil, fmt.Errorf("Invalid relative file")
		}
		pos = p.End
	}
	if pos != size {
		return nil, fmt.Errorf("Incomplete layout")
	}
	ok = true
	return &library{root: root, parts: parts, names: findRenamed(root, parts)}, nil
}

// local is where a shared file sits in the old copy.
func (l *library) local(name string) string {
	if n := l.names[name]; n != "" {
		name = n
	}
	return filepath.FromSlash(name)
}

// findRenamed pairs shared files that are missing from the old copy with files
// that only the old copy has. A wrong guess costs a little reading and nothing
// else, because every piece is checked against the original.
func findRenamed(root *os.Root, parts []segment) map[string]string {
	wanted := map[string]int64{}
	known := map[string]bool{}
	for _, p := range parts {
		if p.Name == "" {
			continue
		}
		known[strings.ToLower(p.Name)] = true
		if p.End-p.Start < 64<<10 {
			continue // cheaper to download
		}
		if _, e := root.Lstat(filepath.FromSlash(p.Name)); os.IsNotExist(e) {
			wanted[p.Name] = p.End - p.Start
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	type old struct {
		name string
		size int64
	}
	var spare []old
	seen := 0
	fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, e error) error {
		if seen++; seen > 200000 {
			return fs.SkipAll
		}
		if e != nil || !d.Type().IsRegular() || known[strings.ToLower(p)] {
			return nil
		}
		if i, e := d.Info(); e == nil && i.Size() >= 64<<10 {
			spare = append(spare, old{p, i.Size()})
		}
		return nil
	})
	out := map[string]string{}
	used := map[string]bool{}
	names := slices.Sorted(maps.Keys(wanted))
	for _, rule := range []func(name string, size int64, o old) bool{
		func(n string, size int64, o old) bool { return o.size == size && path.Base(o.name) == path.Base(n) }, // moved
		func(n string, size int64, o old) bool { return o.size == size && path.Ext(o.name) == path.Ext(n) },   // renamed
		func(n string, _ int64, o old) bool { return strings.EqualFold(path.Base(o.name), path.Base(n)) },     // moved and changed
		func(n string, _ int64, o old) bool { return sameStem(o.name, n) },                                    // new version number
	} {
		for _, n := range names {
			for _, o := range spare {
				if out[n] == "" && !used[o.name] && rule(n, wanted[n], o) {
					out[n], used[o.name] = o.name, true
				}
			}
		}
	}
	return out
}

// sameStem compares names without numbers and separators, so Mod_v1.2.zip and
// Mod-1.10.zip count as two versions of one file.
func sameStem(a, b string) bool {
	plain := func(s string) string {
		s = strings.ToLower(path.Base(filepath.ToSlash(s)))
		ext := path.Ext(s)
		s = strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) {
				return r
			}
			return ' '
		}, strings.TrimSuffix(s, ext))
		words := slices.DeleteFunc(strings.Fields(s), func(w string) bool { return w == "v" || w == "version" })
		if len(words) == 0 {
			return ""
		}
		return strings.Join(words, " ") + ext
	}
	x := plain(a)
	return x != "" && x == plain(b)
}

// previousVersion finds an older download of the same file, newest first.
func previousVersion(dir, name string) string {
	list, _ := os.ReadDir(dir)
	best, when := "", time.Time{}
	for _, d := range list {
		if d.Name() == name || !d.Type().IsRegular() || strings.HasSuffix(d.Name(), ".partial") || !sameStem(d.Name(), name) {
			continue
		}
		if i, e := d.Info(); e == nil && i.Size() >= chunkFrom && i.ModTime().After(when) {
			best, when = d.Name(), i.ModTime()
		}
	}
	return best
}

func (l *library) match(ctx context.Context, off int64, b []byte, h string) bool {
	return l.fill(ctx, off, b) && fmt.Sprintf("%x", sha256.Sum256(b)) == h
}

// fill rebuilds one block from the existing folder without checking its hash.
func (l *library) fill(ctx context.Context, off int64, b []byte) bool {
	p := b
	for j := sort.Search(len(l.parts), func(i int) bool { return l.parts[i].End > off }); len(p) > 0; j++ {
		if ctx.Err() != nil || j >= len(l.parts) {
			return false
		}
		a := l.parts[j]
		k := min(int64(len(p)), a.End-off)
		if a.Name == "" {
			copy(p[:k], a.Data[off-a.Start:])
		} else {
			name := l.local(a.Name)
			info, e := l.root.Lstat(name)
			if e != nil || !info.Mode().IsRegular() || info.Size() < off-a.Start+k {
				return false
			}
			f, e := l.root.Open(name)
			if e != nil {
				return false
			}
			_, e = f.ReadAt(p[:k], off-a.Start)
			f.Close()
			if e != nil {
				return false
			}
		}
		p = p[k:]
		off += k
	}
	return true
}

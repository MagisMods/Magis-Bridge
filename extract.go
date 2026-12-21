package main

import (
	"archive/tar"
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/klauspost/compress/zstd"
)

const maxArchiveEntries = 1000000

func isArchive(name string) bool {
	n := strings.ToLower(name)
	return strings.HasSuffix(n, ".zip") || strings.HasSuffix(n, ".tar.zst")
}

// extractor writes entries below one new folder. Nothing outside it can be
// touched and nothing existing is replaced.
type extractor struct {
	ctx   context.Context
	root  *os.Root
	dir   string
	seen  map[string]bool // lower-case paths, because Windows ignores case
	files int
	tick  func(int64)
}

func (x *extractor) entry(name string, dir bool, size int64, open func() (io.Reader, error)) error {
	if x.files++; x.files > maxArchiveEntries {
		return fmt.Errorf("The archive has too many files")
	}
	name = strings.TrimSuffix(name, "/")
	if e := safeRelative(name); e != nil {
		return e
	}
	low := strings.ToLower(name)
	if known, ok := x.seen[low]; ok && !(dir && known) {
		return fmt.Errorf("The archive contains the same file twice: %q", name)
	}
	x.seen[low] = dir
	path := filepath.FromSlash(name)
	if dir {
		return x.root.MkdirAll(path, 0700)
	}
	if size < 0 {
		return fmt.Errorf("Invalid file size")
	}
	if free, ok := diskAvailable(x.dir); ok && uint64(size)+(64<<20) > free {
		return fmt.Errorf("Not enough free space to extract this archive")
	}
	if e := x.root.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := x.root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	r, e := open()
	if e == nil {
		// Reading one byte past the declared size also forces the ZIP
		// checksum check and exposes archives that lie about their size.
		var n int64
		n, e = io.CopyBuffer(struct{ io.Writer }{f}, struct{ io.Reader }{progressReader{x.ctx, io.LimitReader(r, size+1), x.tick}}, make([]byte, 1<<20))
		if e == nil && n != size {
			e = fmt.Errorf("%q does not match its declared size", name)
		}
		if c, ok := r.(io.Closer); ok {
			c.Close()
		}
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	return e
}

type progressReader struct {
	ctx  context.Context
	r    io.Reader
	tick func(int64)
}

func (p progressReader) Read(b []byte) (int, error) {
	if e := p.ctx.Err(); e != nil {
		return 0, e
	}
	n, e := p.r.Read(b)
	p.tick(int64(n))
	return n, e
}

// extractArchive unpacks beside the archive and returns the new folder. It
// works in a temporary folder that is removed unless every file succeeds.
func extractArchive(ctx context.Context, path string, progress func(done, total int64)) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return "", e
	}
	parent := filepath.Dir(path)
	tmp, e := os.MkdirTemp(parent, ".magis-extract-*")
	if e != nil {
		return "", e
	}
	defer os.RemoveAll(tmp)
	root, e := os.OpenRoot(tmp)
	if e != nil {
		return "", e
	}
	defer root.Close()
	var done, total int64
	x := &extractor{ctx: ctx, root: root, dir: tmp, seen: map[string]bool{}, tick: func(n int64) {
		done += n
		if progress != nil {
			progress(done, total)
		}
	}}
	name := filepath.Base(path)
	if strings.HasSuffix(strings.ToLower(name), ".zip") {
		name = name[:len(name)-4]
		e = x.zip(f, info.Size(), &total)
	} else if strings.HasSuffix(strings.ToLower(name), ".tar.zst") {
		name = name[:len(name)-8]
		e = x.tar(f)
	} else {
		e = fmt.Errorf("Only ZIP and TAR.ZST archives can be extracted")
	}
	if e != nil {
		return "", e
	}
	root.Close()
	// A single top folder becomes the result, avoiding Game/Game.
	from := tmp
	if list, _ := os.ReadDir(tmp); len(list) == 1 && list[0].IsDir() {
		from, name = filepath.Join(tmp, list[0].Name()), list[0].Name()
	}
	if !safeName(name) {
		return "", fmt.Errorf("Unsafe folder name")
	}
	for i := 1; i < 100; i++ {
		target := filepath.Join(parent, name)
		if i > 1 {
			target = filepath.Join(parent, fmt.Sprintf("%s (%d)", name, i))
		}
		if _, e := os.Lstat(target); e == nil {
			continue
		}
		if e = os.Rename(from, target); e == nil {
			return target, nil
		}
		if _, exists := os.Lstat(target); exists != nil {
			return "", e
		}
	}
	return "", fmt.Errorf("Too many folders with this name")
}
func (x *extractor) zip(f *os.File, size int64, total *int64) error {
	z, e := zip.NewReader(f, size)
	if e != nil && !errors.Is(e, zip.ErrInsecurePath) {
		return fmt.Errorf("This ZIP is damaged: %w", e)
	}
	for _, h := range z.File {
		if h.UncompressedSize64 > 1<<42 {
			return fmt.Errorf("Invalid file size")
		}
		*total += int64(h.UncompressedSize64)
		if *total < 0 || *total > 1<<42 {
			return fmt.Errorf("The archive is too large")
		}
	}
	if free, ok := diskAvailable(x.dir); ok && uint64(*total) > free {
		return fmt.Errorf("Extracting needs %.2f GB and %.2f GB is free", float64(*total)/1e9, float64(free)/1e9)
	}
	for _, h := range z.File {
		mode := h.Mode()
		if !mode.IsDir() && !mode.IsRegular() {
			return fmt.Errorf("The archive contains a link or special file: %q", h.Name)
		}
		if h.Flags&1 != 0 {
			return fmt.Errorf("Password-protected ZIPs are not supported")
		}
		if e := x.entry(h.Name, mode.IsDir(), int64(h.UncompressedSize64), func() (io.Reader, error) { return h.Open() }); e != nil {
			return e
		}
	}
	return nil
}
func (x *extractor) tar(f *os.File) error {
	d, e := zstd.NewReader(f, zstd.WithDecoderConcurrency(2), zstd.WithDecoderMaxWindow(128<<20))
	if e != nil {
		return e
	}
	defer d.Close()
	t := tar.NewReader(d)
	for {
		h, e := t.Next()
		if e == io.EOF {
			return nil
		}
		if e != nil && !errors.Is(e, tar.ErrInsecurePath) {
			return fmt.Errorf("This archive is damaged: %w", e)
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir {
			return fmt.Errorf("The archive contains a link or special file: %q", h.Name)
		}
		if e = x.entry(h.Name, h.Typeflag == tar.TypeDir, h.Size, func() (io.Reader, error) { return t, nil }); e != nil {
			return e
		}
	}
}

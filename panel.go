package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var folderLock sync.Mutex

// Called only after the local management origin, session prefix and POST checks.
func panelAction(w http.ResponseWriter, r *http.Request, action string) bool {
	if action != "history" && action != "errors" && action != "get-folder" && action != "set-folder" {
		return false
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fail := func() bool { http.Error(w, "Local data unavailable. Check folder permissions.", 500); return true }
	if action == "history" || action == "errors" {
		journal.Lock()
		path := journal.path
		if action == "errors" && path != "" {
			path = filepath.Join(filepath.Dir(path), "errorlog.txt")
		}
		journal.Unlock()
		info, err := os.Lstat(path)
		if action == "errors" && os.IsNotExist(err) {
			return true
		}
		if err != nil || !info.Mode().IsRegular() {
			return fail()
		}
		f, err := os.Open(path)
		if err != nil {
			return fail()
		}
		defer f.Close()
		const limit = 128 * 1024
		offset := max(int64(0), info.Size()-limit)
		data, err := io.ReadAll(io.NewSectionReader(f, offset, limit))
		if err != nil {
			return fail()
		}
		text := string(data)
		if offset > 0 {
			_, text, _ = strings.Cut(text, "\n")
		}
		io.WriteString(w, text)
		return true
	}
	folderLock.Lock()
	defer folderLock.Unlock()
	base, err := os.UserConfigDir()
	if err != nil {
		return fail()
	}
	dir := filepath.Join(base, "MagisBridge")
	name := filepath.Join(dir, "default-folder.txt")
	if action == "get-folder" {
		info, err := os.Lstat(name)
		if os.IsNotExist(err) {
			return true
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > 32768 {
			return fail()
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return fail()
		}
		w.Write(data)
		return true
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32768))
	path := strings.TrimSpace(string(data))
	if err != nil || strings.ContainsAny(path, "\r\n\x00") || (path != "" && !filepath.IsAbs(path)) {
		http.Error(w, "Choose an absolute folder path.", 400)
		return true
	}
	if path != "" {
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			http.Error(w, "Choose an existing folder.", 400)
			return true
		}
	}
	if os.MkdirAll(dir, 0700) != nil {
		return fail()
	}
	f, err := os.CreateTemp(dir, "destination-*")
	if err != nil {
		return fail()
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(path)
	if f.Close() != nil || err != nil || os.Rename(f.Name(), name) != nil {
		return fail()
	}
	io.WriteString(w, path)
	return true
}

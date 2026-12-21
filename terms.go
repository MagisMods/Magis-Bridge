package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const termsVersion = "1.1"

var termsMu sync.Mutex

func termsPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "MagisBridge", "terms-acceptance.txt"), nil
}
func termsAccepted() bool {
	termsMu.Lock()
	defer termsMu.Unlock()
	path, err := termsPath()
	if err != nil {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1024 {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.HasPrefix(string(data), termsVersion+"\n")
}
func termsAction(w http.ResponseWriter, action string) {
	if action == "terms-status" {
		if termsAccepted() {
			_, _ = w.Write([]byte("accepted"))
		} else {
			_, _ = w.Write([]byte("required"))
		}
		return
	}
	termsMu.Lock()
	defer termsMu.Unlock()
	path, err := termsPath()
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0700)
	}
	if err == nil {
		var f *os.File
		f, err = os.CreateTemp(filepath.Dir(path), "terms-*")
		if err == nil {
			name := f.Name()
			defer os.Remove(name)
			_, err = f.WriteString(termsVersion + "\n" + time.Now().UTC().Format(time.RFC3339) + "\n")
			closeErr := f.Close()
			if err == nil {
				err = closeErr
			}
			if err == nil {
				err = os.Rename(name, path)
			}
		}
	}
	if err != nil {
		http.Error(w, "Unable to save terms acceptance", http.StatusInternalServerError)
		return
	}
	_, _ = w.Write([]byte("accepted"))
}

func nameAction(w http.ResponseWriter, r *http.Request, action string) {
	termsMu.Lock()
	defer termsMu.Unlock()
	path, err := termsPath()
	if err != nil {
		http.Error(w, "Settings unavailable", 500)
		return
	}
	path = filepath.Join(filepath.Dir(path), "display-name.txt")
	if action == "name-get" {
		info, e := os.Lstat(path)
		if os.IsNotExist(e) {
			return
		}
		if e != nil || !info.Mode().IsRegular() || info.Size() > 160 {
			http.Error(w, "Name unavailable", 500)
			return
		}
		data, e := os.ReadFile(path)
		if e != nil {
			http.Error(w, "Name unavailable", 500)
			return
		}
		_, _ = w.Write(data)
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 161))
	name := strings.TrimSpace(string(data))
	if err != nil || name == "" || utf8.RuneCountInString(name) > 40 || len(data) > 160 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		http.Error(w, "Enter a name of up to 40 characters.", 400)
		return
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err == nil {
		var f *os.File
		f, err = os.CreateTemp(filepath.Dir(path), "name-*")
		if err == nil {
			temp := f.Name()
			defer os.Remove(temp)
			_, err = f.WriteString(name)
			closeErr := f.Close()
			if err == nil {
				err = closeErr
			}
			if err == nil {
				err = os.Rename(temp, path)
			}
		}
	}
	if err != nil {
		http.Error(w, "Could not save name.", 500)
		return
	}
	_, _ = w.Write([]byte(name))
}

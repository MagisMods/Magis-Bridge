package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var journal struct {
	sync.Mutex
	path, err string
}

func initFolders() {
	exe, e := os.Executable()
	if e != nil {
		return
	}
	base := filepath.Dir(exe)
	for _, rel := range []string{"Uploads/Files", "Uploads/ZIPs"} {
		if e = os.MkdirAll(filepath.Join(base, rel), 0700); e != nil {
			journal.err = "Extract Magis Bridge to a writable folder. The transfer log is unavailable."
			return
		}
	}
	journal.path = filepath.Join(base, "transferlog.txt")
	legacy := filepath.Join(base, "transferlong.txt")
	if _, e := os.Lstat(journal.path); os.IsNotExist(e) {
		if old, err := os.Lstat(legacy); err == nil && old.Mode().IsRegular() {
			_ = os.Rename(legacy, journal.path)
		}
	}
	writeLog("START", "Magis Bridge", "Application opened")
}
func writeLog(status, name, description string) {
	journal.Lock()
	defer journal.Unlock()
	if journal.path == "" {
		return
	}
	rotateLog(journal.path, 8<<20)
	f, e := os.OpenFile(journal.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if e == nil {
		clean := strings.NewReplacer("\n", " ", "\r", " ", "\t", " ")
		switch status {
		case "ERROR", "STALL", "UNSUCCESSFUL", "FAILED":
			writeErrorEntry(journal.path, fmt.Sprintf("%s\t%s\t%s\t%s\n", time.Now().Format(time.RFC3339), status, clean.Replace(name), clean.Replace(description)))
		}

		_, e = fmt.Fprintf(f, "%s\t%s\t%s\t%s\n", time.Now().Format(time.RFC3339), status, clean.Replace(name), clean.Replace(description))
		ce := f.Close()
		if e == nil {
			e = ce
		}
	}
	if e != nil {
		journal.err = "Could not write transferlog.txt. Check disk space and folder permissions."
	}
}

// rotateLog keeps one previous file once a log reaches its size limit.
func rotateLog(name string, limit int64) {
	if i, e := os.Stat(name); e == nil && i.Size() >= limit {
		_ = os.Remove(name + ".previous")
		_ = os.Rename(name, name+".previous")
	}
}

// Keep a small separate error log alongside the transfer journal.
func writeErrorEntry(path, line string) {
	if path == "" {
		return
	}
	name := filepath.Join(filepath.Dir(path), "errorlog.txt")
	rotateLog(name, 1<<20)
	f, e := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if e != nil {
		return
	}
	_, _ = f.WriteString(line)
	_ = f.Close()
}

func closeJournal() {
	mu.Lock()
	defer mu.Unlock()
	for _, p := range links {
		if p.handler != nil {
			writeLog("PAUSED", p.Name, "App closed. Resume link to continue.")
		}
	}
}

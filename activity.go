package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

type report struct {
	Native       bool
	Done, Total  int64
	Phase        string
	ETA, Elapsed int64
	Job          string
	Seq          int64
}
type heartbeat struct {
	report
	when time.Time
}
type activity struct {
	requests map[int]map[string]int
	name     string
	watch    map[string]uint64
	serial   uint64
	sessions map[string]heartbeat
	online   bool
	raw      int
	sync.Mutex
	recent map[string]time.Time
	last   report
	at     time.Time
}

var tracker *activity

func (a *activity) add(name string) {
	if a == nil {
		return
	}
	a.Lock()
	defer a.Unlock()
	if a.recent == nil || len(a.recent) > 500 {
		a.recent = map[string]time.Time{}
	}
	if time.Since(a.recent[name]) < 10*time.Second {
		return
	}
	a.recent[name] = time.Now()
	writeLog("SENDING", a.name, name)
}
func (a *activity) receive(w http.ResponseWriter, r *http.Request) {
	var x report
	if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&x) != nil || len(x.Job) > 50 || x.Elapsed < 0 || x.Elapsed > 31536000 || x.ETA < -1 || x.ETA > 31536000 {
		http.Error(w, "Invalid progress", 400)
		return
	}
	switch x.Phase {
	case "Waiting for sender", "Downloading", "Verifying", "Repairing", "Completed", "Stopped":
	default:
		http.Error(w, "Invalid phase", 400)
		return
	}
	a.Lock()
	defer a.Unlock()
	if a.sessions == nil {
		a.sessions = map[string]heartbeat{}
	}
	if x.Job == "" || x.Done < 0 || x.Total < x.Done {
		http.Error(w, "Invalid session", 400)
		return
	}
	if old, ok := a.sessions[x.Job]; (!ok && len(a.sessions) < 512) || (ok && x.Seq > old.Seq) {
		a.sessions[x.Job] = heartbeat{x, time.Now()}
		a.last = x
		a.at = time.Now()
		if x.Phase == "Completed" || x.Phase == "Stopped" {
			status := "UNSUCCESSFUL"
			if x.Phase == "Completed" {
				status = "SUCCESS"
			}
			writeLog(status, a.name, fmt.Sprintf("Receiver reported %s after %d s", x.Phase, x.Elapsed))
		}
	}
	w.WriteHeader(204)
}
func (a *activity) snapshot(s *State) {
	a.Lock()
	defer a.Unlock()
	s.Report = a.last
	s.Online = s.Link != "" && a.online
	s.Users = 0
	var latest time.Time
	for id, h := range a.sessions {
		if time.Since(h.when) > 60*time.Second {
			delete(a.sessions, id)
			continue
		}
		if time.Since(h.when) > 15*time.Second || h.Phase == "Completed" || h.Phase == "Stopped" {
			continue
		}
		if h.Phase != "Verifying" {
			s.Users++
		}
		if h.when.After(latest) {
			latest = h.when
			s.Report = h.report
		}
	}
	s.Users += a.raw
	if s.Link == "" {
		s.Users = 0
	}
	if s.Report.Phase != "Completed" && s.Report.Phase != "Stopped" && time.Since(a.at) > 20*time.Second {
		s.Report = report{}
	}
	if s.Report.Phase == "Completed" {
		s.Finished = a.at.Format("15:04:05")
	} else {
		s.Finished = ""
	}
}
func recheck(v *virtualZip, stop chan struct{}) error {
	mu.Lock()
	s.Done = 0
	s.Status = "Verifying originals"
	mu.Unlock()
	spare := make([]byte, chunkSize)
	buf := make([]byte, chunkSize)
	for _, x := range v.files {
		select {
		case <-stop:
			return fmt.Errorf("Canceled")
		default:
		}
		mu.Lock()
		s.Current = x.Name
		mu.Unlock()
		if x.Dir {
			if i, e := os.Stat(x.source.path); e != nil || !os.SameFile(i, x.source.info) || !i.ModTime().Equal(x.source.info.ModTime()) {
				return fmt.Errorf("Folder changed during scan: %s", x.Name)
			}
			continue
		}
		err := func() error {
			f, e := os.Open(x.source.path)
			if e != nil {
				return e
			}
			defer f.Close()
			if !unchanged(f, x.source.info) {
				return fmt.Errorf("File changed")
			}
			var check chan bool
			wait := func() bool {
				if check == nil {
					return true
				}
				ok := <-check
				check = nil
				return ok
			}
			defer wait()
			for j, hash := range x.Hashes {
				select {
				case <-stop:
					return fmt.Errorf("Canceled")
				default:
				}
				n, e := io.ReadFull(f, buf)
				if e != nil && e != io.ErrUnexpectedEOF {
					return e
				}
				if !wait() {
					return fmt.Errorf("Checksum mismatch")
				}
				if j+1 < len(x.Hashes) {
					check = make(chan bool, 1)
					go func(b []byte, ch chan bool, want string) { ch <- fmt.Sprintf("%x", sha256.Sum256(b)) == want }(buf[:n], check, hash)
					buf, spare = spare, buf
				} else if fmt.Sprintf("%x", sha256.Sum256(buf[:n])) != hash {
					return fmt.Errorf("Checksum mismatch")
				}
				mu.Lock()
				s.Done += int64(n)
				mu.Unlock()
			}
			if !unchanged(f, x.source.info) {
				return fmt.Errorf("File changed")
			}
			return nil
		}()
		if err != nil {
			return fmt.Errorf("%s — %w", x.Name, err)
		}
	}
	return nil
}

func (a *activity) rawStart() func() {
	a.Lock()
	a.raw++
	a.Unlock()
	return func() { a.Lock(); a.raw--; a.Unlock() }
}

func (a *activity) watchTab(w http.ResponseWriter, r *http.Request) {
	id := r.Header.Get("X-Magis-Job")
	if id == "" || len(id) > 50 {
		http.Error(w, "Invalid session", 400)
		return
	}
	a.Lock()
	if a.watch == nil {
		a.watch = map[string]uint64{}
	}
	if len(a.watch) > 512 {
		a.Unlock()
		http.Error(w, "Busy", 503)
		return
	}
	a.serial++
	serial := a.serial
	a.watch[id] = serial
	a.Unlock()
	defer func() {
		a.Lock()
		if a.watch[id] == serial {
			delete(a.watch, id)
			h, ok := a.sessions[id]
			if ok && h.Phase != "Stopped" && h.Phase != "Completed" {
				h.when = time.Now().Add(-16 * time.Second)
				time.AfterFunc(3*time.Second, func() {
					a.Lock()
					defer a.Unlock()
					if last, ok := a.sessions[id]; ok && last.Seq == h.Seq {
						writeLog("INTERRUPTED", a.name, "Receiver disconnected before confirmation.")
					}
				})
				a.sessions[id] = h
			}
		}
		a.Unlock()
	}()
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(200)
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for {
		if _, e := w.Write([]byte(".\n")); e != nil {
			return
		}
		if e := http.NewResponseController(w).Flush(); e != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
	}
}

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

type graphSample struct {
	Time     int64    `json:"time"`
	Upload   float64  `json:"upload"`
	Download float64  `json:"download"`
	Latency  *float64 `json:"latency"`
}

func validSamples(samples []graphSample) bool {
	if len(samples) > 120 {
		return false
	}
	now := time.Now().UnixMilli()
	last := int64(0)
	valid := func(n float64) bool { return !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0 && n < 1e9 }
	for _, s := range samples {
		if s.Time <= last || s.Time > now+5000 || !valid(s.Upload) || !valid(s.Download) || (s.Latency != nil && !valid(*s.Latency)) {
			return false
		}
		last = s.Time
	}
	return true
}
func graphHistoryAction(w http.ResponseWriter, r *http.Request, action string) bool {
	if action == "graph-files-get" || action == "graph-files-save" {
		fileGraphAction(w, r, action)
		return true
	}
	if action != "graph-history-get" && action != "graph-history-save" {
		return false
	}
	dir, e := os.UserConfigDir()
	if e != nil {
		http.Error(w, "Graph history unavailable", 500)
		return true
	}
	path := filepath.Join(dir, "MagisBridge", "graph-history.json")
	if action == "graph-history-get" {
		samples := []graphSample{}
		if f, e := os.Open(path); e == nil {
			_ = json.NewDecoder(http.MaxBytesReader(w, f, 65536)).Decode(&samples)
			f.Close()
		}
		if !validSamples(samples) {
			samples = []graphSample{}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(samples)
		return true
	}
	var samples []graphSample
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&samples) != nil || !validSamples(samples) {
		http.Error(w, "Invalid samples", 400)
		return true
	}
	preferenceMu.Lock()
	defer preferenceMu.Unlock()
	if os.MkdirAll(filepath.Dir(path), 0700) != nil {
		http.Error(w, "Could not save graph history", 500)
		return true
	}
	f, e := os.CreateTemp(filepath.Dir(path), "graph-*")
	if e != nil {
		http.Error(w, "Could not save graph history", 500)
		return true
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(samples)
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(f.Name(), path)
	}
	if e != nil {
		http.Error(w, "Could not save graph history", 500)
		return true
	}
	w.WriteHeader(204)
	return true
}

type filePoint struct {
	Time int64   `json:"time"`
	Rate float64 `json:"rate"`
}

func validFilePoints(points []filePoint) bool {
	last, now := int64(0), time.Now().UnixMilli()
	for _, p := range points {
		if p.Time <= last || p.Time > now+5000 || math.IsNaN(p.Rate) || p.Rate < 0 || p.Rate > 1e9 {
			return false
		}
		last = p.Time
	}
	return len(points) <= 90
}

// fileGraphAction keeps the last minute of each share's graph. Share keys grant
// access, so the file stores one-way identifiers instead.
func fileGraphAction(w http.ResponseWriter, r *http.Request, action string) {
	dir, e := os.UserConfigDir()
	if e != nil {
		http.Error(w, "Graph history unavailable", 500)
		return
	}
	path := filepath.Join(dir, "MagisBridge", "graph-files.json")
	id := func(key string) string {
		h := sha256.Sum256([]byte("graph\n" + key))
		return hex.EncodeToString(h[:12])
	}
	if action == "graph-files-get" {
		stored, out := map[string][]filePoint{}, map[string][]filePoint{}
		if f, e := os.Open(path); e == nil {
			_ = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&stored)
			f.Close()
		}
		mu.Lock()
		for key := range links {
			if points := stored[id(key)]; len(points) > 0 && validFilePoints(points) {
				out[key] = points
			}
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
		return
	}
	in, out := map[string][]filePoint{}, map[string][]filePoint{}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in) != nil || len(in) > 128 {
		http.Error(w, "Invalid samples", 400)
		return
	}
	for key, points := range in {
		if !validShareKey(key) || !validFilePoints(points) {
			http.Error(w, "Invalid samples", 400)
			return
		}
		out[id(key)] = points
	}
	b, _ := json.Marshal(out)
	preferenceMu.Lock()
	defer preferenceMu.Unlock()
	if writeAtomic(path, b) != nil {
		http.Error(w, "Could not save graph history", 500)
		return
	}
	w.WriteHeader(204)
}

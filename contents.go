package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (a *activity) trackFile(id int, job string) func() {
	if job == "" || len(job) > 50 {
		job = token()
	}
	a.Lock()
	if a.requests == nil {
		a.requests = make(map[int]map[string]int)
	}
	if a.requests[id] == nil {
		a.requests[id] = map[string]int{}
	}
	a.requests[id][job]++
	a.Unlock()
	return func() {
		a.Lock()
		defer a.Unlock()
		a.requests[id][job]--
		if a.requests[id][job] == 0 {
			delete(a.requests[id], job)
		}
		if len(a.requests[id]) == 0 {
			delete(a.requests, id)
		}
	}
}

type listed struct {
	Cursor int
	Name   string
	Size   int64
	Users  int
}

func contents(w http.ResponseWriter, r *http.Request) {
	mu.Lock()
	p := links[r.FormValue("key")]
	mu.Unlock()
	if p == nil || p.activity == nil {
		http.NotFound(w, r)
		return
	}
	q := strings.ToLower(r.FormValue("search"))
	start, _ := strconv.Atoi(r.FormValue("offset"))
	if start < 0 {
		start = 0
	}
	a := p.activity
	a.Lock()
	users := map[int]int{}
	for id, entries := range a.requests {
		users[id] = len(entries)
	}
	for job, h := range a.sessions {
		if h.Native && h.Phase == "Downloading" && time.Since(h.when) < 15*time.Second && a.requests[-1][job] == 0 {
			users[-1]++
		}
	}
	a.Unlock()
	out := struct {
		Rows    []listed
		Next    int
		More    bool
		Archive int
	}{Archive: users[-1]}
	if p.folder == nil {
		out.Rows = []listed{{0, p.Name, p.size, users[-1]}}
	} else {
		for i := start; i < len(p.folder.files); i++ {
			x := p.folder.files[i]
			if x.Dir {
				continue
			}
			name := strings.TrimPrefix(x.Name, p.Name+"/")
			if q != "" && !strings.Contains(strings.ToLower(name), q) {
				continue
			}
			if len(out.Rows) >= 50 {
				out.More = true
				break
			}
			out.Rows = append(out.Rows, listed{i, name, x.Size, users[i]})
			out.Next = i + 1
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

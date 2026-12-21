package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Files can be added to a link while people download from it. Each addition is
// a share of its own that belongs to the original link, so running downloads
// are never touched. The link lists its additions at /more.
const maxExtras = 50

type extraFile struct {
	Key, Name string
	Size      int64
}

// childrenOf lists additions, oldest first. Caller holds mu.
func childrenOf(key string) (out []string) {
	for k, p := range links {
		if p.Parent == key && key != "" {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool { return links[out[i]].Created < links[out[j]].Created })
	return
}

// checkExtra runs before an addition is published. Caller holds mu.
func checkExtra(parent, source string) error {
	p := links[parent]
	if p == nil || p.Parent != "" {
		return fmt.Errorf("Share not found")
	}
	if p.handler == nil {
		return fmt.Errorf("Resume the link before adding files to it")
	}
	if len(childrenOf(parent)) >= maxExtras {
		return fmt.Errorf("This link already has %d additions", maxExtras)
	}
	for _, k := range append(childrenOf(parent), parent) {
		if links[k].Name == filepath.Base(source) {
			return fmt.Errorf("This link already has something with that name")
		}
	}
	if rel, e := filepath.Rel(p.Source, source); p.Virtual && e == nil && (rel == "." || filepath.IsLocal(rel)) {
		return fmt.Errorf("Keep added files outside the original folder, or the link cannot be reopened later")
	}
	return nil
}

// extrasOf is the public list of running additions.
func extrasOf(key string) []extraFile {
	mu.Lock()
	defer mu.Unlock()
	out := []extraFile{}
	for _, k := range childrenOf(key) {
		if p := links[k]; p.handler != nil && !p.stopped.Load() {
			name := p.Name
			if p.Virtual {
				name += ".zip"
			}
			out = append(out, extraFile{k, name, p.size})
		}
	}
	return out
}
func serveExtras(w http.ResponseWriter, r *http.Request, key string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(extrasOf(key))
}

// resumeExtras reopens additions one after another once the link itself is up.
func resumeExtras(parent string) {
	mu.Lock()
	list := childrenOf(parent)
	mu.Unlock()
	for _, k := range list {
		for wait := 0; ; wait++ {
			mu.Lock()
			p := links[k]
			if p == nil || p.handler != nil || links[parent] == nil || links[parent].handler == nil || wait > 6000 {
				mu.Unlock()
				break
			}
			if !s.Busy && s.Path == "" && restoring == "" {
				resumeLink(k, "", resumeQuick)
				mu.Unlock()
				break
			}
			mu.Unlock()
			time.Sleep(100 * time.Millisecond)
		}
	}
}

// queueExtras adds files that appeared on a link after its download started.
func queueExtras(ctx context.Context, u *url.URL, dst string, client *http.Client) int {
	if currentSettings().SkipExtras {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r, e := http.NewRequestWithContext(ctx, "GET", u.String()+"more", nil)
	if e != nil {
		return 0
	}
	res, e := client.Do(r)
	if e != nil {
		return 0
	}
	defer res.Body.Close()
	var list []extraFile
	if res.StatusCode != 200 || readJSON(res.Body, 256<<10, &list) != nil || len(list) > maxExtras {
		return 0
	}
	added := 0
	key := shareKey(u)
	auth := linkAuth(key)
	queue.Lock()
	defer queue.Unlock()
	for _, x := range list {
		if !validShareKey(x.Key) || x.Key == key || !safeName(x.Name) {
			continue
		}
		if _, e := os.Lstat(filepath.Join(dst, x.Name)); !os.IsNotExist(e) {
			continue
		}
		base := *u
		base.Path = "/" + x.Key + "/"
		done := false
		for _, y := range queue.Items {
			done = done || y.Link == base.String() && y.Destination == dst
		}
		if !done && addToQueue(queueItem{Link: base.String(), Destination: dst, Name: x.Name, Auth: auth}) == nil {
			added++
		}
	}
	if added > 0 {
		saveQueue()
		writeLog("QUEUED", "Download", fmt.Sprintf("%d files added by the sender", added))
	}
	return added
}

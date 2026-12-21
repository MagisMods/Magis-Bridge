package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// inspectLink describes a share before downloading it, including the most
// disk space the download and extraction will need at one time.
func inspectLink(w http.ResponseWriter, r *http.Request) {
	u, e := nativeURL(strings.TrimSpace(r.FormValue("link")))
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	if e := enterPassword(u.String(), r.FormValue("password")); e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	q, _ := http.NewRequestWithContext(ctx, "GET", u.String()+"native-meta", nil)
	res, e := swarmClient().Do(q)
	if e != nil {
		http.Error(w, "The sender is offline or could not be reached.", 502)
		return
	}
	defer res.Body.Close()
	var m nativeMeta
	switch {
	case res.Header.Get("X-Magis-Share") == "password":
		http.Error(w, errPassword.Error(), 401)
		return
	case res.Header.Get("X-Magis-Share") == "expired":
		http.Error(w, "This link has expired.", 410)
		return
	case res.StatusCode == 423:
		http.Error(w, "The sender paused this share.", 409)
		return
	case res.StatusCode != 200 || readJSON(res.Body, 64<<20, &m) != nil || validManifest(&m) != nil:
		http.Error(w, "This link is not available.", 404)
		return
	}
	owner, e := checkOwner(shareKey(u), &m)
	if e != nil {
		http.Error(w, e.Error(), 409)
		return
	}
	out := struct {
		Name, Version, Note                 string
		Owner, OwnerKey, Fingerprint, Trust string
		Expires                             int64
		Size, Need, Peak, Final, Free       int64
		FreeKnown, Enough, Swarm            bool
	}{Name: m.Name, Version: m.Version, Size: m.Size, Need: m.Size, Swarm: res.Header.Get("X-Magis-Swarm") == "1", Owner: owner.Name, OwnerKey: owner.Key, Trust: owner.Trust, Expires: m.Expires}
	if owner.Key != "" {
		out.Fingerprint = fingerprint(owner.Key)
	}
	c := currentSettings()
	dst := strings.TrimSpace(r.FormValue("dst"))
	if filepath.IsAbs(dst) {
		partial := filepath.Join(dst, m.Name+".magis-"+m.Hash[:16]+".partial")
		if i, e := os.Lstat(partial); e == nil && i.Mode().IsRegular() && i.Size() <= m.Size {
			out.Need = m.Size - i.Size()
			if have, ok := loadCheckpoint(partial, i.Size(), &m); ok {
				out.Need = missingBytes(&m, have)
			}
			out.Note = "A partial download was found and will be resumed."
		}
		if _, e := os.Lstat(filepath.Join(dst, m.Name)); e == nil {
			out.Note = "This file already exists in the destination."
		}
	}
	out.Peak, out.Final = out.Need, m.Size
	if c.Extract && isArchive(m.Name) {
		// Shares of original files are stored uncompressed, so the extracted
		// size is about the same. Compressed archives can need more.
		out.Peak += m.Size
		out.Final = 2 * m.Size
		if c.DeleteArchive && !c.KeepSeeding {
			out.Final = m.Size
		}
	}
	if free, ok := diskAvailable(dst); ok && dst != "" {
		out.Free, out.FreeKnown = int64(min(free, 1<<62)), true
		out.Enough = out.Free >= out.Peak
		if !out.Enough {
			out.Note = strings.TrimSpace(out.Note + fmt.Sprintf(" %.2f GB more free space is needed.", float64(out.Peak-out.Free)/1e9))
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var releaseRepo = "MagisMods/Magis-Bridge"
var buildVersion = "v1.5.2-beta"
var repoPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$")
var tagPattern = regexp.MustCompile("^v(0|[1-9][0-9]{0,8})[.](0|[1-9][0-9]{0,8})[.](0|[1-9][0-9]{0,8})$")

func newer(tag, current string) bool {
	a := tagPattern.FindStringSubmatch(tag)
	// Preview and beta builds count as older than the finished release of the same number.
	current, preview := strings.CutSuffix(current, "-preview")
	if !preview {
		current, preview = strings.CutSuffix(current, "-beta")
	}
	b := tagPattern.FindStringSubmatch(current)
	if a == nil || b == nil {
		return false
	}
	for j := 1; j <= 3; j++ {
		x, _ := strconv.Atoi(a[j])
		y, _ := strconv.Atoi(b[j])
		if x != y {
			return x > y
		}
	}
	return preview
}

var updateCache struct {
	sync.Mutex
	checked time.Time
	tag     string
}
var visitRelease = func(string) bool { return false }

func checkRelease(w http.ResponseWriter, r *http.Request, open bool) {
	if !repoPattern.MatchString(releaseRepo) {
		http.Error(w, "Official release repository is not configured for this build.", 503)
		return
	}
	updateCache.Lock()
	defer updateCache.Unlock()
	if time.Since(updateCache.checked) > 15*time.Minute {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/"+releaseRepo+"/releases/latest", nil)
		req.Header.Set("User-Agent", "MagisBridge/"+buildVersion)
		client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, e := client.Do(req)
		if e != nil {
			http.Error(w, "GitHub could not be reached.", 502)
			return
		}
		defer resp.Body.Close()
		var info struct {
			Tag               string `json:"tag_name"`
			Draft, Prerelease bool
		}
		if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&info) != nil || info.Draft || info.Prerelease || !tagPattern.MatchString(info.Tag) {
			http.Error(w, "No accessible stable vX.Y.Z release found. Check GitHub access.", 502)
			return
		}
		updateCache.checked = time.Now()
		updateCache.tag = info.Tag
	}
	available := newer(updateCache.tag, buildVersion)
	if open && available && !visitRelease("https://github.com/"+releaseRepo+"/releases/tag/"+updateCache.tag) {
		http.Error(w, "Could not open the release page.", 500)
		return
	}
	if available && !currentSettings().ManualUpdates && len(updateKeys()) > 0 {
		stageInBackground(updateCache.tag)
	}
	json.NewEncoder(w).Encode(map[string]any{"current": buildVersion, "latest": updateCache.tag, "available": available})
}

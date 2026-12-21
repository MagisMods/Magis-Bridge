package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// UI preferences are local to the user and independent of transfer state.
type graphPreference struct {
	Seconds                int
	Grid, Legend, Separate bool
	View                   string
}
type uiPreferences struct {
	Version   int
	Graphs    map[string]graphPreference
	Favorites []string
}

var preferenceMu sync.Mutex

// Share keys grant access, so favorites are stored as one-way identifiers.
// Keys saved by earlier versions are converted on the next save.
func favoriteID(key string) string {
	h := sha256.Sum256([]byte("favorite\n" + key))
	return "f" + hex.EncodeToString(h[:12])
}
func validFavoriteID(s string) bool {
	b, e := hex.DecodeString(strings.TrimPrefix(s, "f"))
	return e == nil && len(b) == 12 && len(s) == 25
}
func favoriteKeys(stored []string) []string {
	out := []string{}
	mu.Lock()
	defer mu.Unlock()
	for key := range links {
		if slices.Contains(stored, key) || slices.Contains(stored, favoriteID(key)) {
			out = append(out, key)
		}
	}
	return out
}

func defaultPreferences() uiPreferences {
	return uiPreferences{Version: 1, Graphs: map[string]graphPreference{
		"network": {60, true, true, false, "files"}, "sharing": {60, true, true, false, "files"},
	}, Favorites: []string{}}
}
func validPreferences(p uiPreferences) bool {
	if p.Version != 1 || len(p.Favorites) > 500 || len(p.Graphs) != 2 {
		return false
	}
	for _, k := range []string{"network", "sharing"} {
		g, ok := p.Graphs[k]
		if !ok || (g.Seconds != 15 && g.Seconds != 30 && g.Seconds != 60) {
			return false
		}
		switch g.View {
		case "files", "speed", "share", "latency":
		default:
			return false
		}
	}
	for _, k := range p.Favorites {
		if !validShareKey(k) && !validFavoriteID(k) {
			return false
		}
	}
	return true
}
func preferencePath() (string, error) {
	d, e := os.UserConfigDir()
	if e != nil {
		return "", e
	}
	return filepath.Join(d, "MagisBridge", "ui-preferences.json"), nil
}
func readPreferences(path string) (uiPreferences, error) {
	p := defaultPreferences()
	f, e := os.Open(path)
	if os.IsNotExist(e) {
		return p, nil
	}
	if e != nil {
		return p, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 65537))
	if e != nil || len(b) > 65536 {
		return p, fmt.Errorf("Invalid preferences file")
	}
	var stored uiPreferences
	if json.Unmarshal(b, &stored) != nil || !validPreferences(stored) {
		return p, fmt.Errorf("Invalid preferences file")
	}
	return stored, nil
}
func preferencesAction(w http.ResponseWriter, r *http.Request, action string) bool {
	if action != "preferences-get" && action != "preferences-save" {
		return false
	}
	preferenceMu.Lock()
	defer preferenceMu.Unlock()
	path, e := preferencePath()
	if e != nil {
		http.Error(w, "Preferences unavailable", 500)
		return true
	}
	if action == "preferences-get" {
		p, e := readPreferences(path)
		if e != nil {
			http.Error(w, "Preferences unavailable", 500)
			return true
		}
		p.Favorites = favoriteKeys(p.Favorites)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(p)
		return true
	}
	var p uiPreferences
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&p) != nil || !validPreferences(p) {
		http.Error(w, "Invalid preferences", 400)
		return true
	}
	for i, k := range p.Favorites {
		if validShareKey(k) {
			p.Favorites[i] = favoriteID(k)
		}
	}
	b, _ := json.Marshal(p)
	if writeAtomic(path, b) != nil {
		http.Error(w, "Could not save preferences", 500)
		return true
	}
	w.WriteHeader(204)
	return true
}

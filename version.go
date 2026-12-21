package main

import (
	"debug/pe"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type versionGuess struct{ Version, Source string }
type versionResult struct {
	Version  string // empty when nothing reliable was found
	Source   string
	Conflict bool
	Found    []versionGuess
}

var versionText = regexp.MustCompile(`(?i)(?:^|[^0-9a-z.])v?(\d{1,6}(?:\.\d{1,8}){1,3}(?:[-+][0-9a-z.]{1,24})?)(?:$|[^0-9a-z])`)
var acfValue = regexp.MustCompile(`(?i)"(installdir|buildid)"\s+"([^"]{1,200})"`)

func findVersion(s string) string {
	if m := versionText.FindStringSubmatch(s); m != nil {
		return strings.TrimRight(m[1], ".")
	}
	return ""
}
func sameVersion(a, b string) bool {
	trim := func(s string) string {
		for strings.HasSuffix(s, ".0") {
			s = strings.TrimSuffix(s, ".0")
		}
		return strings.ToLower(s)
	}
	return trim(a) == trim(b)
}
func smallFile(path string, limit int64) []byte {
	i, e := os.Lstat(path)
	if e != nil || !i.Mode().IsRegular() || i.Size() > limit {
		return nil
	}
	b, _ := os.ReadFile(path)
	return b
}

// exeVersion reads the fixed version block of a Windows program.
func exeVersion(path string) string {
	i, e := os.Lstat(path)
	if e != nil || !i.Mode().IsRegular() {
		return ""
	}
	f, e := pe.Open(path)
	if e != nil {
		return ""
	}
	defer f.Close()
	s := f.Section(".rsrc")
	if s == nil || s.Size > 64<<20 {
		return ""
	}
	b, e := io.ReadAll(io.LimitReader(s.Open(), 64<<20))
	if e != nil {
		return ""
	}
	at := strings.Index(string(b), "\xbd\x04\xef\xfe\x00\x00\x01\x00")
	if at < 0 || at+16 > len(b) {
		return ""
	}
	hi, lo := binary.LittleEndian.Uint32(b[at+8:]), binary.LittleEndian.Uint32(b[at+12:])
	v := fmt.Sprintf("%d.%d.%d.%d", hi>>16, hi&0xffff, lo>>16, lo&0xffff)
	if sameVersion(v, "1") || sameVersion(v, "0") {
		return "" // build tool defaults say nothing about the game
	}
	return v
}

// detectVersion looks at the selection only. Files that name a version
// outrank program resources, and a folder name is the last resort.
func detectVersion(path string) versionResult {
	var r versionResult
	info, e := os.Lstat(path)
	if e != nil {
		return r
	}
	add := func(v, source string) {
		if v == "" || len(v) > 64 {
			return
		}
		for _, x := range r.Found {
			if sameVersion(x.Version, v) {
				return
			}
		}
		r.Found = append(r.Found, versionGuess{v, source})
	}
	if info.IsDir() {
		for _, name := range []string{"version.txt", "version", "gameversion.txt", "build.txt"} {
			if b := smallFile(filepath.Join(path, name), 4096); b != nil {
				add(findVersion(string(b)), name)
			}
		}
		for _, name := range []string{"version.json", "manifest.json", "modinfo.json", "package.json"} {
			var m map[string]any
			if json.Unmarshal(smallFile(filepath.Join(path, name), 1<<20), &m) == nil {
				for _, k := range []string{"version", "Version", "gameVersion", "version_number"} {
					if v, ok := m[k].(string); ok {
						add(findVersion(v), name)
					}
				}
			}
		}
		entries, _ := os.ReadDir(path)
		seen := 0
		for _, x := range entries {
			low := strings.ToLower(x.Name())
			if !strings.HasSuffix(low, ".exe") || seen >= 12 {
				continue
			}
			helper := false
			for _, skip := range []string{"unins", "crash", "redist", "setup", "install", "launcher", "helper", "dxweb", "eac", "battleye"} {
				helper = helper || strings.Contains(low, skip)
			}
			if !helper {
				seen++
				add(exeVersion(filepath.Join(path, x.Name())), x.Name())
			}
		}
		if strings.EqualFold(filepath.Base(filepath.Dir(path)), "common") {
			lists, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(path)), "appmanifest_*.acf"))
			for _, l := range lists[:min(len(lists), 2000)] {
				var dir, build string
				for _, m := range acfValue.FindAllStringSubmatch(string(smallFile(l, 1<<20)), -1) {
					if strings.EqualFold(m[1], "installdir") {
						dir = m[2]
					} else {
						build = m[2]
					}
				}
				if strings.EqualFold(dir, filepath.Base(path)) && build != "" && len(r.Found) == 0 {
					add("Steam build "+build, "Steam")
				}
			}
		}
	} else if strings.HasSuffix(strings.ToLower(path), ".exe") {
		add(exeVersion(path), filepath.Base(path))
	}
	if len(r.Found) == 0 {
		name := filepath.Base(path)
		if !info.IsDir() {
			for _, x := range []string{".tar.zst", filepath.Ext(name)} {
				name = strings.TrimSuffix(name, x)
			}
		}
		add(findVersion(name), "name")
	}
	if len(r.Found) > 0 {
		r.Version, r.Source = r.Found[0].Version, r.Found[0].Source
	}
	r.Conflict = len(r.Found) > 1
	return r
}
func versionAction(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(r.FormValue("src"), " \"")
	if !filepath.IsAbs(path) {
		http.Error(w, "Choose a file or folder first.", 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(detectVersion(path))
}

// cleanVersion prepares a typed label for the share.
func cleanVersion(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40])
	}
	return s
}

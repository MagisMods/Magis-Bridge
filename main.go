package main

import (
	"archive/tar"
	"archive/zip"
	"compress/flate"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"github.com/klauspost/compress/zstd"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"

	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

//go:embed ui.html
var ui string

//go:embed receive.html
var receive string
var sent atomic.Int64

type meter struct{ http.ResponseWriter }

func (m meter) Write(b []byte) (int, error) {
	g, ok := m.ResponseWriter.(guarded)
	if ok && !g.staged {
		total := 0
		for len(b) > 0 {
			k := min(len(b), 64<<10)
			if e := sendWait(context.Background(), g.lim, k); e != nil {
				return total, e
			}
			n, e := g.Write(b[:k])
			sent.Add(int64(n))
			g.p.uploaded.Add(int64(n))
			total += n
			if e != nil {
				return total, e
			}
			b = b[k:]
		}
		return total, nil
	}
	n, e := m.ResponseWriter.Write(b)
	if !ok {
		sent.Add(int64(n))
	}
	return n, e
}

type State struct {
	Online                    bool
	Users                     int
	Report                    report
	Finished, Current         string
	Virtual                   bool
	Approval                  bool
	Hash                      string
	Active                    bool
	Auth                      string
	Sent                      int64
	Status, Path, Link, Error string
	Done, Total, Size         int64
	Busy                      bool
}

var currentZip *virtualZip
var shareVersion string // label for the share being published
var ready os.FileInfo
var s State
var mu sync.Mutex
var server *http.Server
var cancel chan struct{}

func token() string { b := make([]byte, 24); rand.Read(b); return fmt.Sprintf("%x", b) }
func pack(src, dst, mode string, stop chan struct{}) (path string, err error) {
	src, err = filepath.EvalSymlinks(src)
	if err != nil {
		return
	}
	dst, err = filepath.EvalSymlinks(dst)
	if err != nil {
		return
	}
	src, _ = filepath.Abs(src)
	dst, _ = filepath.Abs(dst)
	base := filepath.Base(src)
	if base == string(os.PathSeparator) || base == "." {
		return "", fmt.Errorf("Choose a folder inside the drive")
	}
	if rel, e := filepath.Rel(src, dst); e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("Choose a destination outside the source")
	}
	type entry struct {
		p string
		i os.FileInfo
	}
	var files []entry
	var total int64
	err = filepath.Walk(src, func(p string, i os.FileInfo, e error) error {
		if e != nil {
			return e
		}
		select {
		case <-stop:
			return fmt.Errorf("Canceled")
		default:
		}
		if !i.IsDir() && !i.Mode().IsRegular() {
			return fmt.Errorf("Remove link or special file from selection: %s", p)
		}
		files = append(files, entry{p, i})
		if !i.IsDir() {
			total += i.Size()
		}
		return nil
	})
	if err != nil {
		return
	}
	mu.Lock()
	s.Total = total
	s.Status = "Packing"
	mu.Unlock()
	out, e := os.CreateTemp(dst, "Magis-*.partial")
	if e != nil {
		return "", e
	}
	defer func() { out.Close(); os.Remove(out.Name()) }()
	archiveHash := sha256.New()
	output := io.MultiWriter(out, archiveHash)
	fast := mode == "zstd"
	ext := ".zip"
	var records []record
	var enc *zstd.Encoder
	var tw *tar.Writer
	if fast {
		ext = ".tar.zst"
		enc, e = zstd.NewWriter(output, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(min(8, runtime.GOMAXPROCS(0))), zstd.WithConcurrentBlocks(true), zstd.WithEncoderCRC(true))
		if e != nil {
			return "", e
		}
		defer enc.Close()
		tw = tar.NewWriter(enc)
	}
	z := zip.NewWriter(output)
	var compressor *flate.Writer
	z.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) {
		if compressor == nil {
			compressor, _ = flate.NewWriter(w, flate.BestSpeed)
		} else {
			compressor.Reset(w)
		}
		return compressor, nil
	})
	buf := make([]byte, 1024*1024)
	for _, f := range files {
		select {
		case <-stop:
			return "", fmt.Errorf("Canceled")
		default:
		}
		h, e := zip.FileInfoHeader(f.i)
		if e != nil {
			return "", e
		}
		name, e := filepath.Rel(filepath.Dir(src), f.p)
		if e != nil {
			return "", e
		}
		h.Name = filepath.ToSlash(name)
		if f.i.IsDir() {
			h.Name += "/"
		} else if mode != "store" && (mode == "all" || !strings.Contains("|.mp4|.mkv|.mov|.zip|.7z|.rar|.jpg|.jpeg|.png|.webp|.mp3|.flac|.gz|.zst|", "|"+strings.ToLower(filepath.Ext(name))+"|")) {
			h.Method = zip.Deflate
		}
		var w io.Writer
		if fast {
			th, err := tar.FileInfoHeader(f.i, "")
			if err != nil {
				return "", err
			}
			th.Name = h.Name
			th.Format = tar.FormatPAX
			e = tw.WriteHeader(th)
			w = tw
		} else {
			w, e = z.CreateHeader(h)
		}
		hash := sha256.New()
		records = append(records, record{h.Name, hash.Sum(nil), f.i.IsDir()})
		if e != nil {
			return "", e
		}
		if f.i.IsDir() {
			continue
		}
		w = io.MultiWriter(w, hash)
		e = func() error {
			in, e := os.Open(f.p)
			if e != nil {
				return e
			}
			defer in.Close()
			var count int64
			for {
				select {
				case <-stop:
					return fmt.Errorf("Canceled")
				default:
				}
				n, r := in.Read(buf)
				if n > 0 {
					if _, e = w.Write(buf[:n]); e != nil {
						return e
					}
					count += int64(n)
					mu.Lock()
					s.Done += int64(n)
					mu.Unlock()
				}
				if r == io.EOF {
					break
				}
				if r != nil {
					return r
				}
			}
			i, e := in.Stat()
			if e != nil {
				return e
			}
			if count != f.i.Size() || !i.ModTime().Equal(f.i.ModTime()) || !os.SameFile(i, f.i) {
				return fmt.Errorf("Source changed: %s", f.p)
			}
			return nil
		}()
		records[len(records)-1].sum = hash.Sum(nil)
		if e != nil {
			return "", e
		}
	}
	if fast {
		e = tw.Close()
		if e == nil {
			e = enc.Close()
		}
	} else {
		e = z.Close()
	}
	if e != nil {
		return "", e
	}
	if e = out.Sync(); e != nil {
		return "", e
	}
	if e = out.Close(); e != nil {
		return "", e
	}
	if e = verify(out.Name(), fast, records, stop); e != nil {
		return "", e
	}
	check, e := digest(out.Name(), stop)
	if e != nil {
		return "", e
	}
	if check != fmt.Sprintf("%x", archiveHash.Sum(nil)) {
		return "", fmt.Errorf("Archive SHA-256 mismatch")
	}
	for _, v := range files {
		i, e := os.Stat(v.p)
		if e != nil || !os.SameFile(i, v.i) || i.Size() != v.i.Size() || !i.ModTime().Equal(v.i.ModTime()) {
			return "", fmt.Errorf("Source changed: %s", v.p)
		}
	}
	mu.Lock()
	s.Hash = check
	mu.Unlock()
	path = filepath.Join(dst, base+"-"+token()[:10]+ext)
	return path, os.Rename(out.Name(), path)
}
func download(path string, rec savedShare, initial os.FileInfo) http.Handler {
	key, checksum := rec.Key, rec.Hash
	a := tracker
	if a == nil {
		a = &activity{}
	}
	blocks := blockHashes
	v := currentZip
	version := shareVersion
	lists := &chunkServer{}
	size := initial.Size()
	if v != nil {
		size = v.size
		blocks = v.blocks
	}
	meta := nativeMeta{Name: filepath.Base(path), Size: size, Hash: checksum, Blocks: blocks, Version: version, Expires: rec.Expires}
	meta.Owner = signOwner(key, &meta)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "private, no-store")
		if r.URL.Path == "/"+key+"/watch" {
			a.watchTab(w, r)
			return
		}
		if r.URL.Path == "/"+key+"/ping" {
			w.WriteHeader(204)
			return
		}
		if r.URL.Path == "/"+key+"/progress" {
			a.receive(w, r)
			return
		}
		if v != nil && r.URL.Path == "/"+key+"/list" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(v.files)
			return
		}
		if v != nil && strings.HasPrefix(r.URL.Path, "/"+key+"/file/") {
			idx, e := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"+key+"/file/"))
			if e != nil || idx < 0 || idx >= len(v.files) || v.files[idx].Dir || (r.Method != "GET" && r.Method != "HEAD") {
				http.NotFound(w, r)
				return
			}
			if r.Method == "GET" && r.Header.Get("X-Magis-Job") == "" {
				defer a.rawStart()()
			}
			if r.Method == "GET" {
				defer a.trackFile(idx, r.Header.Get("X-Magis-Job"))()
			}
			a.add("Sending " + v.files[idx].Name)
			v.serveOriginal(w, r, v.files[idx])
			return
		}
		if at, ok := strings.CutPrefix(r.URL.Path, "/"+key+"/chunks/"); ok {
			i, e := strconv.Atoi(at)
			switch {
			case e != nil || i < 0 || r.Method != "GET" || v == nil && i > 0 || v != nil && (i >= len(v.parts) || v.parts[i].path == ""):
				http.NotFound(w, r)
			case v == nil:
				lists.serve(w, r, 0, path, initial)
			default:
				lists.serve(w, r, i, v.parts[i].path, v.parts[i].info)
			}
			return
		}
		if r.URL.Path == "/"+key+"/layout" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(layout(v, filepath.Base(path), size))
			return
		}
		if r.URL.Path == "/"+key+"/native-meta" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(meta)
			return
		}
		if r.URL.Path == "/"+key+"/blocks" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(blocks)
			return
		}
		if r.URL.Path == "/"+key+"/" {
			info := map[string]any{"name": filepath.Base(path), "size": size, "hash": checksum, "folder": v != nil}
			if meta.Owner != nil {
				info["owner"] = meta.Owner.Name + " · " + fingerprint(meta.Owner.Key)
			}
			page, _ := json.Marshal(info)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
			io.WriteString(w, strings.Replace(receive, "__META__", string(page), 1))
			return
		}
		if r.URL.Path != "/"+key+"/data" || (r.Method != "GET" && r.Method != "HEAD") {
			http.NotFound(w, r)
			return
		}
		if r.Method == "GET" && r.Header.Get("X-Magis-Job") == "" {
			defer a.rawStart()()
		}
		if r.Method == "GET" {
			defer a.trackFile(-1, r.Header.Get("X-Magis-Job"))()
		}
		if v != nil {
			a.add("Sending " + filepath.Base(path))
			v.serve(w, r, filepath.Base(path))
			return
		}
		f, e := os.Open(path)
		if e != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		i, e := f.Stat()
		if e != nil || !os.SameFile(i, initial) || i.Size() != initial.Size() || !i.ModTime().Equal(initial.ModTime()) {
			http.Error(w, "Archive changed", 409)
			return
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(path)}))
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Content-Type", "application/octet-stream")
		a.add("Sending " + filepath.Base(path))
		if adaptive(w, r, f, i.Size()) {
			return
		}
		http.ServeContent(meter{w}, r, "data", i.ModTime(), f)
	})
}
func failed(srv *http.Server, e error) {
	mu.Lock()
	defer mu.Unlock()
	if server == srv {
		server = nil
		network = State{Error: e.Error()}
	}
}
func main() {
	if watchUpdate(os.Args) {
		return
	}
	initStartupLog()
	loadSettings()
	if !claimInstance() {
		return
	}
	if startStagedUpdate() {
		return
	}
	initFolders()
	defer closeJournal()
	loadSaved()
	loadRevoked()
	go governBandwidth()
	go refreshSeeds()
	go stayAwake()
	go watchExpiry(context.Background())
	go runDirectory(context.Background())
	loadQueue()
	go runQueue()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		log.Fatal(e)
	}
	origin := "http://" + l.Addr().String()
	prefix := "/" + token() + "/"
	go func() {
		log.Print(http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Frame-Options", "DENY")
			if r.Host != l.Addr().String() || !strings.HasPrefix(r.URL.Path, prefix) {
				http.NotFound(w, r)
				return
			}
			if r.URL.Path == prefix {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				io.WriteString(w, ui)
				return
			}
			if r.Method != "POST" || r.Header.Get("Origin") != origin {
				http.Error(w, "Denied", 403)
				return
			}
			a := strings.TrimPrefix(r.URL.Path, prefix)
			if a == "terms-status" || a == "terms-accept" {
				termsAction(w, a)
				return
			}
			if !termsAccepted() {
				http.Error(w, "Accept the Terms of Service to continue", http.StatusForbidden)
				return
			}
			if a == "name-get" || a == "name-save" {
				nameAction(w, r, a)
				return
			}
			if a == "inspect" {
				inspectLink(w, r)
				return
			}
			if a == "detect-version" {
				versionAction(w, r)
				return
			}
			if a == "estimate" {
				estimate(w, r)
				return
			}
			if a == "github-open" {
				openGithubShortcut(w, r)
				return
			}
			if a == "updates" || a == "release" {
				checkRelease(w, r, a == "release")
				return
			}
			if graphHistoryAction(w, r, a) || settingsAction(w, r, a) || swarmAction(w, r, a) || queueAction(w, r, a) || finishedAction(w, a) || updateAction(w, r, a) || identityAction(w, r, a) || directoryAction(w, r, a) {
				return
			}
			if preferencesAction(w, r, a) {
				return
			}
			if panelAction(w, r, a) {
				return
			}
			if a == "native-refresh" || a == "native-start" || a == "native-stop" || a == "native-delete" || a == "native-state" {
				nativeAPI(w, r, a)
				return
			}
			if a == "contents" {
				contents(w, r)
				return
			}
			if a == "file" || a == "folder" {
				typ := "OpenFileDialog"
				prop := "FileName"
				if a == "folder" {
					typ = "FolderBrowserDialog"
					prop = "SelectedPath"
				}
				b, e := choosePath(typ, prop)
				if e != nil {
					http.Error(w, "Picker unavailable. Paste the path instead.", 500)
					return
				}
				if e == nil {
					io.WriteString(w, strings.TrimSpace(string(b)))
				}
				return
			}
			mu.Lock()
			defer mu.Unlock()
			src := strings.Trim(r.FormValue("src"), " \"")
			dst := strings.Trim(r.FormValue("dst"), " \"")
			mode := r.FormValue("mode")
			if a == "detect" {
				a = "existing"
				if i, e := os.Stat(src); e == nil && i.IsDir() {
					a = "stream"
				}
			}
			if !s.Busy && (a == "reset" || a == "stream" || a == "existing" || a == "pack") {
				tracker = nil
			}
			switch {
			case a == "connect":
				if network.Auth != "" {
					go openTailscale(network.Auth)
				} else if server == nil {
					openNetwork()
				}
			case a == "open" && network.Auth != "":
				openTailscale(network.Auth)
			case a == "retry" && server == nil:
				for _, p := range links {
					if p.handler != nil {
						openNetwork()
						break
					}
				}
			case a == "resume" && !s.Busy && s.Path == "":
				resumeLink(r.FormValue("key"), "", resumeQuick)
			case a == "recheck" && !s.Busy && s.Path == "":
				resumeLink(r.FormValue("key"), "", resumeDeep)
			case a == "relocate" && !s.Busy && s.Path == "" && src != "":
				resumeLink(r.FormValue("key"), src, resumeQuick)
			case a == "update-share" && !s.Busy && s.Path == "":
				resumeLink(r.FormValue("key"), "", resumeUpdate)
			case a == "pause-all":
				if restoring != "" && cancel != nil {
					close(cancel)
					cancel = nil
				}
				for key := range links {
					pauseLink(key)
				}
			case a == "pause-link":
				pauseLink(r.FormValue("key"))
			case a == "reroll" && !s.Busy && s.Path == "":
				if e := rerollLink(r.FormValue("key")); e != nil {
					s.Error = e.Error()
				}
			case a == "access":
				if e := changeAccess(r.FormValue("key"), r.FormValue("password"), r.FormValue("clear") == "yes", r.FormValue("hours")); e != nil {
					s.Error = e.Error()
				}
			case a == "remove":
				if e := removeLink(r.FormValue("key")); e != nil {
					s.Error = e.Error()
				}
			case a == "reset" && !s.Busy:
				currentZip = nil
				ready = nil
				blockHashes = nil
				s = State{}
			case a == "stream" && !s.Busy && src != "":
				i, e := os.Stat(src)
				if e != nil || !i.IsDir() {
					s = State{Error: "Choose a folder first"}
					break
				}
				s = State{Busy: true, Status: "Counting files"}
				cancel = make(chan struct{})
				currentZip = nil
				go func(stop chan struct{}) {
					v, e := prepareFolder(src, stop)
					if e == nil {
						e = recheck(v, stop)
					}
					mu.Lock()
					defer mu.Unlock()
					if e != nil {
						s = State{Error: e.Error()}
						return
					}
					ready = i
					currentZip = v
					s = State{Virtual: true, Status: "Ready", Size: v.size, Path: filepath.Base(filepath.Clean(src)) + ".zip", Hash: fmt.Sprintf("%x", v.whole.Sum(nil))}
				}(cancel)
			case a == "cancel" && s.Busy && cancel != nil:
				close(cancel)
				cancel = nil
			case a == "share" && !s.Busy && s.Path != "":
				s.Error = ""
				shareVersion = cleanVersion(r.FormValue("version"))
				at, e := parseExpiry(r.FormValue("hours"))
				if e != nil {
					s.Error = e.Error()
					break
				}
				options = shareOptions{Password: r.FormValue("password"), Expires: at, Parent: r.FormValue("parent")}
				if e := publish(""); e != nil {
					s.Error = e.Error()
				}
			case a == "existing" && !s.Busy:
				currentZip = nil
				i, e := os.Stat(src)
				if e != nil || !i.Mode().IsRegular() {
					s = State{Error: "Select a single file"}
				} else {
					s = State{Busy: true, Status: "Reading"}
					cancel = make(chan struct{})
					go func(stop chan struct{}) {
						hash, e := digest(src, stop)
						mu.Lock()
						defer mu.Unlock()
						if e != nil {
							s = State{Error: e.Error()}
						} else {
							s = State{Status: "Ready", Path: src, Size: i.Size(), Hash: hash}
							ready = i
						}
					}(cancel)
				}
			case a == "pack" && !s.Busy && src != "" && dst != "":
				currentZip = nil
				s = State{Busy: true, Status: "Scanning"}
				cancel = make(chan struct{})
				go func(stop chan struct{}) {
					p, e := pack(src, dst, mode, stop)
					mu.Lock()
					defer mu.Unlock()
					s.Busy = false
					if e != nil {
						s.Status = "Stopped"
						s.Error = e.Error()
					} else if i, e := os.Stat(p); e == nil {
						ready = i
						s.Path = p
						s.Size = i.Size()
						s.Status = "Ready"
					} else {
						s.Error = e.Error()
						s.Status = "Stopped"
					}
				}(cancel)
			}
			json.NewEncoder(w).Encode(snapshot())
		})))
	}()
	desktop(origin + prefix)
}

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// updateKey lists the trusted Ed25519 public keys, separated by commas so a key
// can be replaced over two releases. It is set by the release build. Without it
// automatic installation is off and only the release page is offered.
var updateKey = ""
var releaseBase = "https://github.com/"

const updateContext = "magis-bridge-update-1\n"
const updateLimit = 256 << 20

type updateManifest struct {
	Version, SHA256 string
	Size            int64
}

var updateJob struct {
	sync.Mutex
	busy  bool
	state string
	ready string // verified version waiting to be installed
	done  int64
	total int64
}

func updateKeys() (out []ed25519.PublicKey) {
	for _, s := range strings.Split(updateKey, ",") {
		if b, e := base64.StdEncoding.DecodeString(strings.TrimSpace(s)); e == nil && len(b) == ed25519.PublicKeySize {
			out = append(out, b)
		}
	}
	return
}

// readManifest trusts nothing until a listed key has signed the exact bytes.
// The version must match the release and be newer than this app, so an old
// signed release cannot be offered again.
func readManifest(raw, sig []byte, tag string) (updateManifest, error) {
	var m updateManifest
	b, e := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	ok := false
	for _, k := range updateKeys() {
		ok = ok || e == nil && ed25519.Verify(k, append([]byte(updateContext), raw...), b)
	}
	if !ok {
		return m, fmt.Errorf("The update signature is not valid")
	}
	if json.Unmarshal(raw, &m) != nil || m.Version != tag || !tagPattern.MatchString(m.Version) || m.Size < 1<<20 || m.Size > updateLimit || len(m.SHA256) != 64 {
		return m, fmt.Errorf("The update manifest is not valid")
	}
	if _, e := hex.DecodeString(m.SHA256); e != nil || !newer(m.Version, buildVersion) {
		return m, fmt.Errorf("This update is not newer than the installed version")
	}
	return m, nil
}
func updateClient() *http.Client {
	return &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		base, _ := url.Parse(releaseBase)
		if len(via) > 4 || r.URL.Scheme != "https" || !(r.URL.Host == base.Host || strings.HasSuffix(r.URL.Hostname(), ".githubusercontent.com")) {
			return fmt.Errorf("Unexpected redirect")
		}
		return nil
	}}
}
func fetchAsset(ctx context.Context, tag, name string, limit int64) (io.ReadCloser, error) {
	r, e := http.NewRequestWithContext(ctx, "GET", releaseBase+releaseRepo+"/releases/download/"+tag+"/"+name, nil)
	if e != nil {
		return nil, e
	}
	r.Header.Set("User-Agent", "MagisBridge/"+buildVersion)
	res, e := updateClient().Do(r)
	if e != nil {
		return nil, fmt.Errorf("GitHub could not be reached")
	}
	if res.StatusCode != 200 || res.ContentLength > limit {
		res.Body.Close()
		return nil, fmt.Errorf("This release has no signed update")
	}
	return struct {
		io.Reader
		io.Closer
	}{io.LimitReader(res.Body, limit+1), res.Body}, nil
}

type updatePaths struct{ exe, staged, previous, manifest, sig, health, blocked string }

func updateFiles() (updatePaths, error) {
	exe, e := os.Executable()
	if e != nil {
		return updatePaths{}, e
	}
	d, e := os.UserConfigDir()
	if e != nil {
		return updatePaths{}, e
	}
	d = filepath.Join(d, "MagisBridge")
	stem := strings.TrimSuffix(exe, filepath.Ext(exe))
	return updatePaths{exe, stem + ".update" + filepath.Ext(exe), stem + ".previous" + filepath.Ext(exe), filepath.Join(d, "update.json"), filepath.Join(d, "update.json.sig"), filepath.Join(d, "update-health.txt"), filepath.Join(d, "update-blocked.txt")}, nil
}

// checkStaged verifies a downloaded update again, right before it is used.
func checkStaged(p updatePaths) (string, error) {
	raw, sig := smallFile(p.manifest, 64<<10), smallFile(p.sig, 4096)
	var peek updateManifest
	if raw == nil || sig == nil || json.Unmarshal(raw, &peek) != nil {
		return "", fmt.Errorf("No update is ready")
	}
	m, e := readManifest(raw, sig, peek.Version)
	if e != nil {
		return "", e
	}
	if string(smallFile(p.blocked, 200)) == m.Version {
		return "", fmt.Errorf("%s did not start correctly before and was rolled back", m.Version)
	}
	i, e := os.Lstat(p.staged)
	if e != nil || !i.Mode().IsRegular() || i.Size() != m.Size {
		return "", fmt.Errorf("The downloaded update is incomplete")
	}
	f, e := os.Open(p.staged)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil || hex.EncodeToString(h.Sum(nil)) != strings.ToLower(m.SHA256) {
		return "", fmt.Errorf("The downloaded update does not match its signature")
	}
	return m.Version, nil
}
func clearStaged(p updatePaths) { os.Remove(p.staged); os.Remove(p.manifest); os.Remove(p.sig) }

func stageUpdate(ctx context.Context, tag string, progress func(done, total int64)) error {
	p, e := updateFiles()
	if e != nil {
		return e
	}
	if len(updateKeys()) == 0 {
		return fmt.Errorf("This build has no update key. Use the release page.")
	}
	if string(smallFile(p.blocked, 200)) == tag {
		return fmt.Errorf("%s did not start correctly before and was rolled back. A newer release will be offered.", tag)
	}
	if v, e := checkStaged(p); e == nil && v == tag {
		return nil
	}
	clearStaged(p)
	get := func(name string) ([]byte, error) {
		r, e := fetchAsset(ctx, tag, name, 64<<10)
		if e != nil {
			return nil, e
		}
		defer r.Close()
		return io.ReadAll(r)
	}
	raw, e := get("update.json")
	if e != nil {
		return e
	}
	sig, e := get("update.json.sig")
	if e != nil {
		return e
	}
	m, e := readManifest(raw, sig, tag)
	if e != nil {
		return e
	}
	r, e := fetchAsset(ctx, tag, "MagisBridge.exe", m.Size)
	if e != nil {
		return e
	}
	defer r.Close()
	f, e := os.OpenFile(p.staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if e != nil {
		return fmt.Errorf("The app folder is not writable, so the update cannot be installed here")
	}
	var done int64
	_, e = io.Copy(f, progressReader{ctx, r, func(n int64) {
		done += n
		progress(done, m.Size)
		receiveWait(ctx, int(n)) // updates respect the download limit
	}})
	if e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e == nil {
		e = writeAtomic(p.manifest, raw)
	}
	if e == nil {
		e = writeAtomic(p.sig, sig)
	}
	if e == nil {
		_, e = checkStaged(p)
	}
	if e != nil {
		clearStaged(p)
	}
	return e
}

// swapUpdate puts the verified file in place, keeping the running version.
func swapUpdate(p updatePaths) error {
	if e := os.Remove(p.previous); e != nil && !os.IsNotExist(e) {
		return fmt.Errorf("An earlier copy is still open. Restart Windows and try again.")
	}
	if e := os.Rename(p.exe, p.previous); e != nil {
		return fmt.Errorf("The app folder is not writable")
	}
	if e := os.Rename(p.staged, p.exe); e != nil {
		if back := os.Rename(p.previous, p.exe); back != nil {
			log.Printf("Restore after failed update: %v", back)
		}
		return fmt.Errorf("The update could not be put in place")
	}
	return nil
}

// installUpdate swaps the files and starts the old version as a watcher. The
// caller must exit afterwards so the new version can start.
func installUpdate() error {
	p, e := updateFiles()
	if e != nil {
		return e
	}
	v, e := checkStaged(p)
	if e != nil {
		return e
	}
	if e = swapUpdate(p); e != nil {
		return e
	}
	os.Remove(p.manifest)
	os.Remove(p.sig)
	os.Remove(p.health)
	if e = exec.Command(p.previous, "--watch-update", p.exe, strconv.Itoa(os.Getpid()), v).Start(); e != nil {
		os.Remove(p.exe)
		os.Rename(p.previous, p.exe)
		return fmt.Errorf("The updater could not start. Nothing was changed.")
	}
	return nil
}

var healthWait = 90 * time.Second

// watchUpdate runs from the previous version. It starts the new one and puts
// the old one back if the new one closes early or never reports ready.
func watchUpdate(args []string) bool {
	if len(args) != 5 || args[1] != "--watch-update" {
		return false
	}
	p, e := updateFiles()
	exe, version := args[2], args[4]
	pid, pe := strconv.Atoi(args[3])
	self, _ := os.Executable()
	if e != nil || pe != nil || filepath.Dir(exe) != filepath.Dir(self) {
		return true
	}
	waitExit(pid, 30*time.Second)
	cmd := exec.Command(exe)
	ended := make(chan struct{})
	started := cmd.Start() == nil
	if started {
		go func() { cmd.Wait(); close(ended) }()
		limit := time.After(healthWait)
		for waiting := true; waiting; {
			select {
			case <-ended:
				waiting = false
			case <-limit:
				waiting = false
			case <-time.After(200 * time.Millisecond):
			}
			if string(smallFile(p.health, 200)) == version {
				return true
			}
		}
		cmd.Process.Kill()
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
		}
	}
	writeAtomic(p.blocked, []byte(version))
	for range 50 {
		if e := os.Remove(exe); e == nil || os.IsNotExist(e) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if os.Rename(self, exe) == nil {
		exec.Command(exe).Start()
	} else {
		exec.Command(self).Start()
	}
	return true
}

// reportHealthy is called once the window is ready for use.
func reportHealthy() {
	if p, e := updateFiles(); e == nil {
		writeAtomic(p.health, []byte(buildVersion))
		// The watcher closes once it sees this, then its copy is not needed.
		for range 20 {
			if e := os.Remove(p.previous); e == nil || os.IsNotExist(e) {
				return
			}
			time.Sleep(time.Second)
		}
	}
}

// startStagedUpdate installs a waiting update before the app opens, when no
// transfer can be interrupted. It reports whether this process should exit.
func startStagedUpdate() bool {
	p, e := updateFiles()
	if e != nil || currentSettings().ManualUpdates {
		return false
	}
	if _, e = os.Lstat(p.staged); e != nil {
		return false
	}
	if _, e = checkStaged(p); e != nil {
		log.Printf("Discarding update: %v", e)
		clearStaged(p)
		return false
	}
	if e = installUpdate(); e != nil {
		log.Printf("Update not installed: %v", e)
		return false
	}
	return true
}
func transfersActive() bool {
	busy := downloading()
	mu.Lock()
	defer mu.Unlock()
	return busy || s.Busy || snapshot().Users > 0
}
func stageInBackground(tag string) {
	updateJob.Lock()
	defer updateJob.Unlock()
	if updateJob.busy || updateJob.ready == tag {
		return
	}
	updateJob.busy, updateJob.state, updateJob.done, updateJob.total = true, "Downloading "+tag, 0, 0
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		e := stageUpdate(ctx, tag, func(done, total int64) {
			updateJob.Lock()
			updateJob.done, updateJob.total = done, total
			updateJob.Unlock()
		})
		updateJob.Lock()
		defer updateJob.Unlock()
		updateJob.busy = false
		if e != nil {
			updateJob.state = e.Error()
			return
		}
		updateJob.ready, updateJob.state = tag, tag+" is verified and ready to install"
	}()
}

var exitForUpdate = func() { closeJournal(); os.Exit(0) }

func updateAction(w http.ResponseWriter, r *http.Request, action string) bool {
	switch action {
	case "update-state":
	case "update-get":
		updateCache.Lock()
		tag := updateCache.tag
		updateCache.Unlock()
		if tag == "" || !newer(tag, buildVersion) {
			http.Error(w, "No newer release was found.", 409)
			return true
		}
		stageInBackground(tag)
	case "update-install":
		if transfersActive() {
			http.Error(w, "Finish or stop current transfers first.", 409)
			return true
		}
		if e := installUpdate(); e != nil {
			http.Error(w, e.Error(), 409)
			return true
		}
		w.WriteHeader(204)
		time.AfterFunc(300*time.Millisecond, exitForUpdate)
		return true
	default:
		return false
	}
	updateJob.Lock()
	defer updateJob.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"Signed": len(updateKeys()) > 0, "Busy": updateJob.busy, "State": updateJob.state, "Ready": updateJob.ready, "Done": updateJob.done, "Total": updateJob.total})
	return true
}

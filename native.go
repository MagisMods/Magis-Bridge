package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

type nativeMeta struct {
	Name    string
	Size    int64
	Hash    string
	Blocks  []string
	Version string     `json:",omitempty"`
	Expires int64      `json:",omitempty"`
	Owner   *ownerCard `json:",omitempty"`
}
type nativeStatus struct {
	ReuseFolder, OutputFolder   string
	DiskInfo                    string
	Retry                       string
	Refresh                     bool
	Busy, HasPartial            bool
	Phase, Error, Route, Detail string
	Switches                    uint64
	Reused                      int64
	Done, Total                 int64
	Speed                       float64
	LatencyMs                   float64
	LatencyAvailable            bool
	WireSpeed, EffectiveSpeed   float64
	Peers                       int
	PeerBytes                   int64
	Name, Version               string
	Owner, OwnerKey, Trust      string // who signed the share
	NeedPassword                bool
	File, Note                  string // finished file and what happened to it
}

func nativeURL(raw string) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.RawQuery != "" {
		return nil, fmt.Errorf("Use an HTTPS Magis Bridge share link")
	}
	if u.Fragment != "" {
		if h, b := linkBackups(raw); h == "" || len(b) == 0 {
			return nil, fmt.Errorf("Use an HTTPS Magis Bridge share link")
		}
		u.Fragment, u.RawFragment = "", ""
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/"
	return u, nil
}

// automaticLibrary selects only a directory whose name matches the manifest.
// Its contents are still verified against block hashes before reuse.
func automaticLibrary(destination, name string) (base, output string) {
	stem := name
	for _, ext := range []string{".tar.zst", ".zip", ".zst"} {
		if strings.HasSuffix(strings.ToLower(stem), ext) {
			stem = stem[:len(stem)-len(ext)]
			break
		}
	}
	if stem == "" || stem == "." || stem == ".." || filepath.Base(stem) != stem {
		return "", destination
	}
	isDir := func(path string) bool {
		i, e := os.Lstat(path)
		return e == nil && i.IsDir() && i.Mode()&os.ModeSymlink == 0
	}
	if strings.EqualFold(filepath.Base(destination), stem) && isDir(destination) {
		return destination, filepath.Join(filepath.Dir(destination), "Magis Bridge Downloads")
	}
	candidate := filepath.Join(destination, stem)
	if !strings.EqualFold(candidate, filepath.Join(destination, name)) && isDir(candidate) {
		return candidate, destination
	}
	return "", destination
}

func validManifest(m *nativeMeta) error {
	if m.Expires < 0 || m.Size < 0 || m.Size > 1<<40 || !safeName(m.Name) || len(m.Version) > 64 || strings.IndexFunc(m.Version, unicode.IsControl) >= 0 || len(m.Hash) != 64 || int64(len(m.Blocks)) != (m.Size+chunkSize-1)/chunkSize {
		return fmt.Errorf("Invalid manifest fields")
	}
	if _, e := hex.DecodeString(m.Hash); e != nil {
		return fmt.Errorf("Invalid archive hash")
	}
	for _, h := range m.Blocks {
		if _, e := hex.DecodeString(h); len(h) != 64 || e != nil {
			return fmt.Errorf("Invalid block hash")
		}
	}
	return nil
}

func nativeReceive(ctx context.Context, raw, dst string, reuse ...string) (returnErr error) {
	u, e := nativeURL(raw)
	if e != nil {
		return e
	}
	route := chooseRoute(ctx, u)
	writeLog("START", "Download", "Fetching manifest")
	defer func() {
		if returnErr != nil {
			if ctx.Err() != nil {
				writeLog("STOPPED", "Download", "Download stopped.")
			} else {
				writeLog("ERROR", "Download", returnErr.Error())
			}
		} else {
			writeLog("COMPLETE", "Download", "Final SHA-256 passed")
		}
	}()
	if route.peer != nil {
		defer route.peer.CloseIdleConnections()
	}
	client := &http.Client{Transport: route, Timeout: 120 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return fmt.Errorf("Redirect refused") }}
	// Piece downloads use an inactivity timeout instead of a total time limit.
	data := &http.Client{Transport: route, CheckRedirect: client.CheckRedirect}
	get := func(endpoint string) (*http.Response, error) {
		r, e := http.NewRequestWithContext(ctx, "GET", u.String()+endpoint, nil)
		if e != nil {
			return nil, e
		}
		return client.Do(r)
	}
	if k := loadKnown(u.String()); linkAuth(shareKey(u)) == "" {
		rememberAuth(shareKey(u), k.Auth)
	}
	res, spare, known, e := findManifest(ctx, u, raw, get)
	if e != nil {
		return e
	}
	var m nativeMeta
	e = json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&m)
	res.Body.Close()
	switch {
	case res.Header.Get("X-Magis-Share") == "revoked":
		return fmt.Errorf("The sender removed this link.")
	case res.Header.Get("X-Magis-Share") == "expired" || expired(m.Expires):
		return fmt.Errorf("This link has expired.")
	case res.Header.Get("X-Magis-Share") == "password":
		jobFrom(ctx).update(func(s *nativeStatus) { s.NeedPassword = true })
		return errPassword
	case res.StatusCode == 429:
		return fmt.Errorf("Too many wrong passwords. Try again in 30 seconds.")
	case res.StatusCode == 423:
		return fmt.Errorf("The sender paused this share. Try again later.")
	case e != nil || res.StatusCode != 200:
		return fmt.Errorf("Invalid native manifest")
	}
	if currentSettings().Public {
		learnHost(u.Host)
	}
	viaBackup := res.Header.Get("X-Magis-Backup") == "1"
	if e = validManifest(&m); e != nil {
		return e
	}
	owner, e := checkOwner(shareKey(u), &m)
	jobFrom(ctx).update(func(s *nativeStatus) {
		s.Name, s.Version = m.Name, m.Version
		s.Owner, s.OwnerKey, s.Trust = owner.Name, owner.Key, owner.Trust
	})
	if e != nil {
		return e
	}
	if strings.TrimSpace(dst) == "" {
		return fmt.Errorf("Choose a destination folder")
	}
	dst, e = filepath.Abs(dst)
	if e != nil {
		return e
	}
	if len(reuse) == 0 || strings.TrimSpace(reuse[0]) == "" {
		base, output := automaticLibrary(dst, m.Name)
		if base != "" {
			if output != dst {
				if e := os.MkdirAll(output, 0700); e != nil {
					return fmt.Errorf("Could not create separate download folder: %w", e)
				}
				info, e := os.Lstat(output)
				if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
					return fmt.Errorf("Unsafe download folder")
				}
			}
			dst = output
			reuse = []string{base}
		}
	}
	jobFrom(ctx).update(func(s *nativeStatus) {
		s.OutputFolder = dst
		if len(reuse) > 0 {
			s.ReuseFolder = reuse[0]
		}
	})
	var local *library
	if len(reuse) > 0 && reuse[0] != "" {
		base, e := filepath.Abs(reuse[0])
		if e != nil {
			return e
		}
		rel, e := filepath.Rel(base, dst)
		if e == nil && (rel == "." || filepath.IsLocal(rel)) {
			return fmt.Errorf("Choose a destination outside your game folder")
		}
		local, e = loadLibrary(base, m.Size, get)
		if e != nil && !viaBackup {
			return e
		}
		if e != nil { // reuse needs the sender; the download does not
			local = nil
		} else {
			defer local.root.Close()
		}
	} else if old := previousVersion(dst, m.Name); old != "" && !viaBackup {
		// An older download of the same file sits next to the new one.
		if l, e := loadLibrary(dst, m.Size, get); e == nil {
			if len(l.parts) == 1 && l.parts[0].Name == m.Name {
				local, l.names = l, map[string]string{m.Name: old}
				jobFrom(ctx).update(func(s *nativeStatus) { s.ReuseFolder = filepath.Join(dst, old) })
			}
			defer l.root.Close()
		}
	}
	defer func() {
		if returnErr == nil {
			queueExtras(ctx, u, dst, client)
		}
	}()
	final := filepath.Join(dst, m.Name)
	if _, e = os.Lstat(final); !os.IsNotExist(e) {
		if n := queueExtras(ctx, u, dst, client); n > 0 {
			return fmt.Errorf("You already have this file. Files added later were put in the queue: %d", n)
		}
		return fmt.Errorf("Destination already exists")
	}
	partial := final + ".magis-" + m.Hash[:16] + ".partial"
	if i, e := os.Lstat(partial); e == nil && !i.Mode().IsRegular() {
		return fmt.Errorf("Unsafe partial file")
	}
	f, e := os.OpenFile(partial, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return e
	}
	if _, taken := partials.LoadOrStore(partial, true); taken {
		return fmt.Errorf("This file is already being downloaded")
	}
	defer partials.Delete(partial)
	job := jobFrom(ctx)
	job.Lock()
	job.partial = partial
	job.identity = info
	job.Unlock()
	original := info.Size()
	if original > m.Size {
		return fmt.Errorf("Unexpected partial size")
	}
	saved, resumable := loadCheckpoint(partial, original, &m)
	if free, ok := diskAvailable(dst); ok {
		required := uint64(m.Size - original)
		if resumable {
			required = uint64(missingBytes(&m, saved))
		}
		jobFrom(ctx).update(func(s *nativeStatus) {
			s.DiskInfo = fmt.Sprintf("Download needs %.2f GB more · %.2f GB free before transfer", float64(required)/1e9, float64(free)/1e9)
		})
		if required > free {
			return fmt.Errorf("Not enough space for this download. Free space and resume.")
		}
	}
	if res.Header.Get("X-Magis-Direct") == "1" && m.Size > 0 {
		route.size = m.Size
		route.parts = res.Header.Get("X-Magis-Parts") == "1"
		route.start(ctx, client, u.String())
		defer route.stop()
	}
	route.diag.since = time.Now()
	finalStats := false
	defer func() {
		if !finalStats {
			route.diag.finish(true)
		}
	}()
	if e = ctx.Err(); e != nil {
		return e
	}
	jobFrom(ctx).update(func(s *nativeStatus) { s.Total = m.Size; s.Done = 0; s.Phase = "Downloading" })
	id := token()
	ctx = context.WithValue(ctx, jobKey{}, id)
	finishReport := startReporting(client, u.String()+"progress", id, m.Size)
	defer func() { finishReport(returnErr) }()
	watch, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	go watchSpeed(watch)
	var changes *delta
	if local != nil && res.Header.Get("X-Magis-Delta") == "1" {
		changes = newDelta(local, data, u.String(), id, m.Size)
		defer func() {
			if changes.saved > 0 {
				writeLog("DELTA", "Download", fmt.Sprintf("%.2fMB rebuilt from the old copy", float64(changes.saved)/1e6))
			}
		}()
	}
	var swarm *swarmNode
	if currentSettings().Swarm && res.Header.Get("X-Magis-Swarm") == "1" && len(m.Blocks) > 0 {
		store := newStore(&m, fileReader(f))
		if resumable {
			for i := range m.Blocks {
				store.set(i, saved.has(i))
			}
		} else if original > 0 {
			jobFrom(ctx).update(func(s *nativeStatus) { s.Phase = "Repairing" })
			e = store.recheck(ctx, int((original+chunkSize-1)/chunkSize), func(i int) {
				jobFrom(ctx).update(func(s *nativeStatus) { s.Done = min(m.Size, int64(i)*chunkSize) })
			})
			if e != nil {
				return e
			}
			jobFrom(ctx).update(func(s *nativeStatus) { s.Phase = "Downloading" })
		}
		me := known.identity
		me.Backups = spare
		me = me.clean()
		swarm = startNode(context.Background(), swarmClient(), u.String(), shareKey(u), &m, store, me)
		remember := knownSwarm{Link: u.String(), Hash: m.Hash, identity: me, Auth: linkAuth(shareKey(u))}
		remember.save()
		defer func() {
			// Finished downloads need no rejoin record.
			if returnErr == nil {
				if p := knownPath(remember.Link); p != "" {
					os.Remove(p)
				}
			} else {
				remember.Backups = swarm.backups()
				remember.save()
			}
		}()
		swarm.job.Store(&id)
		job.node.Store(swarm)
		kept := false
		defer func() {
			job.node.Store(nil)
			if !kept {
				store.swap(nil)
				swarm.close()
			}
		}()
		if e = swarmTransfer(ctx, swarm, data, u.String(), partial, f, local, changes); e != nil {
			return e
		}
		// Keep sharing from the finished file only when the user opted in.
		defer func() {
			if returnErr == nil && currentSettings().KeepSeeding {
				if e := adoptSeed(u.String(), swarm, final); e == nil {
					kept = true
				} else {
					writeLog("SWARM", m.Name, e.Error())
				}
			}
		}()
	} else {
		// This path writes in order and rehashes on resume, so an older piece
		// map would only become stale.
		os.Remove(checkpointPath(partial))
		if e = singleTransfer(ctx, route, data, u.String(), &m, f, original, local, changes); e != nil {
			return e
		}
	}
	route.diag.finish(true)
	finalStats = true
	verifyStart := time.Now()
	route.stop()
	jobFrom(ctx).update(func(s *nativeStatus) { s.Phase = "Verifying"; s.Done = 0; s.LatencyAvailable = false })
	if e = f.Sync(); e != nil {
		return e
	}
	if _, e = f.Seek(0, 0); e != nil {
		return e
	}
	hash := sha256.New()
	buf := make([]byte, chunkSize)
	for {
		if e = ctx.Err(); e != nil {
			return e
		}
		n, err := f.Read(buf)
		hash.Write(buf[:n])
		jobFrom(ctx).update(func(s *nativeStatus) { s.Done += int64(n) })
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != m.Hash {
		if swarm != nil {
			// Something changed saved pieces on disk. Keep only the good ones.
			swarm.store.recheck(ctx, len(m.Blocks), nil)
			if e := saveCheckpoint(partial, f, swarm.store); e != nil {
				return e
			}
			return fmt.Errorf("Some saved pieces changed on disk and were discarded. Resume to repair the download.")
		}
		return fmt.Errorf("Final SHA-256 mismatch; partial retained")
	}
	writeLog("VERIFY", "Download", fmt.Sprintf("Final sync and SHA-256 %.2fs, %.2f MB/s", time.Since(verifyStart).Seconds(), float64(m.Size)/1e6/time.Since(verifyStart).Seconds()))
	if swarm != nil {
		swarm.store.swap(nil)
	}
	if e = f.Close(); e != nil {
		return e
	}
	if _, e = os.Lstat(final); !os.IsNotExist(e) {
		return fmt.Errorf("Destination appeared during transfer")
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = os.Link(partial, final); e != nil {
		return fmt.Errorf("Cannot finalize without overwriting: %w", e)
	}
	os.Remove(checkpointPath(partial))
	jobFrom(ctx).update(func(s *nativeStatus) { s.File = final })
	return os.Remove(partial)
}

// singleTransfer is the original in-order download from the sender alone. It
// remains the default and the fallback when swarm is off or unavailable.
func singleTransfer(ctx context.Context, route *route, client *http.Client, base string, m *nativeMeta, f *os.File, original int64, local *library, changes *delta) error {
	var feedback pacing
	var e error
	start := time.Now()
	var done, received int64
	seen := map[string]int64{}
	buf := make([]byte, chunkSize)
	spare := make([]byte, chunkSize)
	// Only one verified block can be in flight to disk. Join before reusing
	// its buffer, reading a duplicate, syncing, or closing on any error.
	var pending func() error
	drain := func() error {
		if pending == nil {
			return nil
		}
		join := pending
		pending = nil
		return join()
	}
	defer drain()
	// Up to three read-ahead buffers, one current block, and one disk writer.
	type preload struct {
		data  []byte
		ready <-chan result
	}
	var ahead [3]preload
	for j := range ahead[:2] {
		ahead[j].data = make([]byte, chunkSize)
	}
	ctx, stopRequests := context.WithCancel(ctx)
	defer func() {
		stopRequests()
		for _, q := range ahead {
			if q.ready != nil {
				<-q.ready
			}
		}
	}()
	var reused int64

	for i, h := range m.Blocks {
		if e = ctx.Err(); e != nil {
			return e
		}
		off := int64(i) * chunkSize
		n := int(min(int64(chunkSize), m.Size-off))
		b := buf[:n]
		if off+int64(n) <= original {
			_, e = f.ReadAt(b, off)
		} else {
			e = io.EOF
		}
		valid := e == nil && fmt.Sprintf("%x", sha256.Sum256(b)) == h
		already := valid
		if !valid {
			if old, ok := seen[h]; ok {
				if e = drain(); e != nil {
					return e
				}
				_, e = f.ReadAt(b, old)
				valid = e == nil && fmt.Sprintf("%x", sha256.Sum256(b)) == h
			}
		}
		if !valid && local != nil {
			valid = local.match(ctx, off, b, h)
			if !valid {
				var wire int64
				valid, wire = changes.rebuild(ctx, off, b, h)
				received += wire
				if valid {
					reused -= wire // only the local part was reused
				}
			}
		}
		if valid {
			reused += int64(n)
			route.diag.Lock()
			route.diag.reuse += int64(n)
			route.diag.Unlock()
		} else {
			var active <-chan result
			slot := &ahead[i%len(ahead)]
			if slot.ready != nil {
				active = slot.ready
				slot.ready = nil
				buf, slot.data = slot.data, buf
				b = buf[:n]
			} else {
				active = fetch(ctx, client, base+"data", m, i, b)
			}
			if local == nil && off+int64(n) >= original && feedback.delay < time.Millisecond {
				depth := 2
				if route.paths.quic.Load() != nil && (received >= 4*chunkSize || route.paths.parallel()) {
					depth = 3
				}
				for j := i + 1; j <= i+depth && j < len(m.Blocks); j++ {
					q := &ahead[j%len(ahead)]
					if q.ready != nil {
						continue
					}
					want := m.Blocks[j]
					duplicate := false
					for k := i; k < j; k++ {
						if m.Blocks[k] == want {
							duplicate = true
							break
						}
					}
					if _, exists := seen[want]; exists || duplicate {
						break
					}
					length := min(int64(chunkSize), m.Size-int64(j)*chunkSize)
					if q.data == nil {
						q.data = make([]byte, chunkSize)
					}
					q.ready = fetch(ctx, client, base+"data", m, j, q.data[:length])
				}
			}
			res := <-active
			if res.err != nil {
				return res.err
			}
			received += res.wire
			feedback.observe(res.latency)
		}
		if e = drain(); e != nil {
			return e
		}
		if !already {
			finished := make(chan error, 1)
			var elapsed time.Duration
			go func() {
				startWrite := time.Now()
				_, err := f.WriteAt(b, off)
				elapsed = time.Since(startWrite)
				finished <- err
			}()
			pending = func() error {
				if err := <-finished; err != nil {
					return err
				}
				pause := time.Now()
				err := feedback.yield(ctx, elapsed)
				route.diag.Lock()
				route.diag.pause += time.Since(pause)
				route.diag.disk += elapsed
				route.diag.writes++
				route.diag.Unlock()
				return err
			}
			buf, spare = spare, buf
		}
		route.diag.finish(false)
		seen[h] = off
		done += int64(n)
		jobFrom(ctx).update(func(s *nativeStatus) {
			s.Done = done
			s.Reused = reused
			s.Speed = float64(received) / time.Since(start).Seconds()
			s.LatencyAvailable = false
			if l := route.paths.quic.Load(); l != nil && !l.off.Load() {
				s.LatencyMs = float64(l.conn.ConnectionStats().SmoothedRTT) / float64(time.Millisecond)
				s.LatencyAvailable = s.LatencyMs > 0
			}
		})
	}
	if e = drain(); e != nil {
		return e
	}
	return ctx.Err()
}

func nativeAPI(w http.ResponseWriter, r *http.Request, a string) {
	nativeJob.Lock()
	defer nativeJob.Unlock()
	switch a {
	case "native-refresh":
		if nativeJob.refresh != nil && nativeJob.Status.Refresh {
			select {
			case nativeJob.refresh <- struct{}{}:
			default:
			}
		}
	case "native-delete":
		if nativeJob.Cancel != nil {
			http.Error(w, "Stop the download first.", 409)
			return
		}
		if u, e := nativeURL(nativeJob.raw); e == nil {
			os.Remove(knownPath(u.String()))
		}
		if path := nativeJob.partial; path != "" {
			if i, e := os.Lstat(path); e == nil {
				if !i.Mode().IsRegular() || nativeJob.identity == nil || !os.SameFile(i, nativeJob.identity) || !strings.HasSuffix(path, ".partial") {
					http.Error(w, "Partial file changed. Nothing deleted.", 409)
					return
				}
				os.Remove(checkpointPath(path))
				if e = os.Remove(path); e != nil {
					http.Error(w, e.Error(), 409)
					return
				}
			} else if !os.IsNotExist(e) {
				http.Error(w, e.Error(), 409)
				return
			}
		}
		nativeJob.partial = ""
		nativeJob.identity = nil
		nativeJob.Status = nativeStatus{}
	case "native-start":
		if nativeJob.Cancel != nil {
			http.Error(w, "Download already running", 409)
			return
		}
		if e := enterPassword(r.FormValue("link"), r.FormValue("password")); e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		nativeJob.start(r.FormValue("link"), r.FormValue("dst"), r.FormValue("reuse"), func(nativeStatus, error) {
			if !relaunching.Load() {
				runQueue()
			}
		})
	case "native-stop":
		nativeJob.stopLocked()
	}
	w.Header().Set("Content-Type", "application/json")
	nativeJob.Status.Busy = nativeJob.Cancel != nil
	nativeJob.Status.HasPartial = nativeJob.partial != ""
	json.NewEncoder(w).Encode(nativeJob.Status)
}

// enterPassword prepares a protected link for use.
func enterPassword(raw, password string) error {
	u, e := nativeURL(raw)
	if e != nil || password == "" {
		return nil // the download reports a bad link itself
	}
	auth, e := passwordAuth(shareKey(u), password)
	if e == nil {
		rememberAuth(shareKey(u), auth)
	}
	return e
}

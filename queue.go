package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// The download queue holds share links, so it is protected on disk in the same
// way as shares. Up to four run at a time.
type queueItem struct {
	ID, Link, Destination, Reuse string
	Name, Status, Error          string
	Auth                         string // stretched link password
	Priority                     int32
	File, Note                   string
}

const (
	queueWaiting = "Waiting"
	queueActive  = "Downloading"
	queueFailed  = "Failed"
	queueStopped = "Paused"
	queueDone    = "Completed"
)

var queue struct {
	sync.Mutex
	Items  []queueItem
	Paused bool
	path   string
	jobs   map[string]*downloadJob // running entries by ID
}
var relaunching atomic.Bool

func loadQueue() {
	d, e := os.UserConfigDir()
	if e != nil {
		return
	}
	queue.Lock()
	defer queue.Unlock()
	queue.path = filepath.Join(d, "MagisBridge", "queue.dat")
	b, e := os.ReadFile(queue.path)
	if e == nil {
		b, e = protect(b, false)
	}
	var saved struct {
		Items  []queueItem
		Paused bool
	}
	if e != nil || json.Unmarshal(b, &saved) != nil || len(saved.Items) > 200 {
		return
	}
	for _, x := range saved.Items {
		if _, e := nativeURL(x.Link); e != nil {
			continue
		}
		if x.Status == queueActive {
			x.Status = queueWaiting // the app closed during this download
		}
		queue.Items = append(queue.Items, x)
	}
	queue.Paused = saved.Paused
}

// saveQueue is called with the queue locked.
func saveQueue() error {
	if queue.path == "" {
		return nil
	}
	b, e := json.Marshal(struct {
		Items  []queueItem
		Paused bool
	}{queue.Items, queue.Paused})
	if e == nil {
		b, e = protect(b, true)
	}
	if e != nil {
		return e
	}
	return writeAtomic(queue.path, b)
}

// runQueue starts waiting downloads while there is room, the most important
// first and otherwise in list order.
func runQueue() {
	queue.Lock()
	defer queue.Unlock()
	if queue.Paused {
		return
	}
	if queue.jobs == nil {
		queue.jobs = map[string]*downloadJob{}
	}
	room := max(1, currentSettings().Parallel) - len(queue.jobs)
	if nativeJob.running() {
		room--
	}
	for ; room > 0; room-- {
		var next *queueItem
		for i := range queue.Items {
			x := &queue.Items[i]
			if x.Status == queueWaiting && queue.jobs[x.ID] == nil && (next == nil || x.Priority > next.Priority) {
				next = x
			}
		}
		if next == nil {
			return
		}
		j, id := &downloadJob{}, next.ID
		j.priority.Store(next.Priority)
		queue.jobs[id] = j
		next.Status, next.Error, next.Note = queueActive, "", ""
		if u, e := nativeURL(next.Link); e == nil {
			rememberAuth(shareKey(u), next.Auth)
		}
		j.Lock()
		j.start(next.Link, next.Destination, next.Reuse, func(st nativeStatus, e error) { queueFinished(id, st, e) })
		j.Unlock()
		saveQueue()
	}
}
func queueFinished(id string, st nativeStatus, e error) {
	queue.Lock()
	delete(queue.jobs, id)
	for i := range queue.Items {
		x := &queue.Items[i]
		if x.ID != id {
			continue
		}
		if st.Name != "" {
			x.Name = st.Name
		}
		switch {
		case e == nil:
			x.Status, x.File, x.Note, x.Auth = queueDone, st.File, st.Note, ""
		case e == context.Canceled:
			if x.Status == queueActive {
				x.Status = queueWaiting // the whole queue was paused
			}
		default:
			x.Status, x.Error = queueFailed, e.Error()
		}
		saveQueue()
		break
	}
	queue.Unlock()
	runQueue()
}

// pauseDownloads stops everything that is downloading and holds the queue.
func pauseDownloads() {
	nativeJob.stop()
	queue.Lock()
	defer queue.Unlock()
	pauseQueue()
	saveQueue()
}
func pauseQueue() {
	queue.Paused = true
	for _, j := range queue.jobs {
		j.stop()
	}
}

// addToQueue appends one download. Caller holds the queue lock.
func addToQueue(x queueItem) error {
	u, e := nativeURL(x.Link)
	if e != nil {
		return e
	}
	if !filepath.IsAbs(x.Destination) {
		return fmt.Errorf("Choose a destination folder")
	}
	if len(queue.Items) >= 200 {
		return fmt.Errorf("The queue is full. Remove finished entries first.")
	}
	for i, y := range queue.Items {
		if v, _ := nativeURL(y.Link); v == nil || v.String() != u.String() || y.Destination != x.Destination {
			continue
		}
		if y.Status != queueDone {
			return fmt.Errorf("This download is already in the queue")
		}
		queue.Items = append(queue.Items[:i:i], queue.Items[i+1:]...) // download it again
		break
	}
	if x.Name == "" {
		x.Name = u.Hostname()
	}
	x.ID, x.Status = newPeerID(), queueWaiting
	queue.Items = append(queue.Items, x)
	return nil
}
func queueAction(w http.ResponseWriter, r *http.Request, action string) bool {
	if !strings.HasPrefix(action, "queue-") {
		return false
	}
	queue.Lock()
	at := -1
	id := r.FormValue("id")
	for i, x := range queue.Items {
		if id != "" && x.ID == id {
			at = i
		}
	}
	move := func(to int) {
		if at >= 0 && to >= 0 && to < len(queue.Items) {
			x := queue.Items[at]
			queue.Items = append(queue.Items[:at:at], queue.Items[at+1:]...)
			queue.Items = append(queue.Items[:to:to], append([]queueItem{x}, queue.Items[to:]...)...)
		}
	}
	problem := ""
	switch action {
	case "queue-get":
	case "queue-add":
		p, _ := strconv.Atoi(r.FormValue("priority"))
		x := queueItem{Link: strings.TrimSpace(r.FormValue("link")), Destination: strings.TrimSpace(r.FormValue("dst")), Reuse: r.FormValue("reuse"), Priority: int32(max(-1, min(1, p)))}
		e := error(nil)
		if u, bad := nativeURL(x.Link); bad == nil {
			if x.Auth, e = passwordAuth(shareKey(u), r.FormValue("password")); x.Auth == "" {
				x.Auth = linkAuth(shareKey(u))
			}
		}
		if e == nil {
			e = addToQueue(x)
		}
		if e != nil {
			problem = e.Error()
		}
	case "queue-top":
		move(0)
	case "queue-up":
		move(at - 1)
	case "queue-down":
		move(at + 1)
	case "queue-remove":
		if at >= 0 && queue.jobs[id] != nil {
			problem = "Pause the download first"
		} else if at >= 0 {
			queue.Items = append(queue.Items[:at:at], queue.Items[at+1:]...)
		}
	case "queue-clear":
		var left []queueItem
		for _, x := range queue.Items {
			if x.Status != queueDone {
				left = append(left, x)
			}
		}
		queue.Items = left
	case "queue-stop":
		if at >= 0 && (queue.Items[at].Status == queueActive || queue.Items[at].Status == queueWaiting) {
			queue.Items[at].Status = queueStopped
			if j := queue.jobs[id]; j != nil {
				j.stop()
			}
		}
	case "queue-retry":
		if at >= 0 && (queue.Items[at].Status == queueFailed || queue.Items[at].Status == queueStopped) {
			x := &queue.Items[at]
			if u, e := nativeURL(x.Link); e == nil && r.FormValue("password") != "" {
				if x.Auth, e = passwordAuth(shareKey(u), r.FormValue("password")); e != nil {
					problem = e.Error()
					break
				}
			}
			x.Status, x.Error = queueWaiting, ""
		}
	case "queue-priority":
		if p, e := strconv.Atoi(r.FormValue("priority")); at >= 0 && e == nil && p >= -1 && p <= 1 {
			queue.Items[at].Priority = int32(p)
			if j := queue.jobs[id]; j != nil {
				j.priority.Store(int32(p))
			}
		}
	case "queue-open":
		if at < 0 || queue.Items[at].File == "" || !openFolder(filepath.Dir(queue.Items[at].File)) {
			problem = "Could not open the folder"
		}
	case "queue-pause":
		pauseQueue()
	case "queue-resume":
		queue.Paused = false
	default:
		queue.Unlock()
		return false
	}
	if problem == "" && action != "queue-get" && saveQueue() != nil {
		problem = "Could not save the queue"
	}
	queue.Unlock()
	if problem != "" {
		http.Error(w, problem, 400)
		return true
	}
	runQueue()
	type row struct {
		ID, Name, Destination, Status, Error, Note, Phase string
		Priority                                          int32
		Done, Total                                       int64
		Speed                                             float64
		File, NeedPassword                                bool
	}
	out := struct {
		Items  []row
		Paused bool
	}{Items: []row{}}
	queue.Lock()
	out.Paused = queue.Paused
	for _, x := range queue.Items {
		v := row{ID: x.ID, Name: x.Name, Destination: x.Destination, Status: x.Status, Error: x.Error, Note: x.Note, Priority: x.Priority, File: x.File != "", NeedPassword: x.Status == queueFailed && x.Error == errPassword.Error()}
		if j := queue.jobs[x.ID]; j != nil {
			st := j.state()
			v.Phase, v.Done, v.Total, v.Speed = st.Phase, st.Done, st.Total, st.WireSpeed
			if st.Name != "" {
				v.Name = st.Name
			}
		}
		out.Items = append(out.Items, v)
	}
	queue.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
	return true
}

// finishedAction works on the last completed download. The path always comes
// from this app's own state, never from the request.
func finishedAction(w http.ResponseWriter, action string) bool {
	if action != "done-open" && action != "done-extract" && action != "done-delete" {
		return false
	}
	nativeJob.Lock()
	path, busy := nativeJob.Status.File, nativeJob.Cancel != nil
	nativeJob.Unlock()
	if path == "" || busy {
		http.Error(w, "No finished download.", 409)
		return true
	}
	switch action {
	case "done-open":
		if !openFolder(filepath.Dir(path)) {
			http.Error(w, "Could not open the folder.", 500)
			return true
		}
	case "done-extract":
		ctx, cancel := context.WithCancel(withJob(context.Background(), &nativeJob))
		nativeJob.Lock()
		if nativeJob.Cancel != nil {
			nativeJob.Unlock()
			cancel()
			http.Error(w, "A download is running.", 409)
			return true
		}
		nativeJob.Cancel = cancel
		nativeJob.Unlock()
		go func() {
			defer cancel()
			extractFinished(ctx, path)
			nativeJob.Lock()
			nativeJob.Cancel = nil
			nativeJob.Status.Phase = "Completed"
			nativeJob.Unlock()
			runQueue()
		}()
	case "done-delete":
		seeds.Lock()
		for _, s := range seeds.all {
			if s.Path == path && s.node != nil {
				seeds.Unlock()
				http.Error(w, "This file is being seeded. Remove it from Seeding first.", 409)
				return true
			}
		}
		seeds.Unlock()
		i, e := os.Lstat(path)
		if e == nil && i.Mode().IsRegular() {
			e = os.Remove(path)
		}
		if e != nil && !os.IsNotExist(e) {
			http.Error(w, "Could not delete the file.", 500)
			return true
		}
		nativeJob.update(func(s *nativeStatus) { s.File = ""; s.Note = "File deleted" })
	}
	w.WriteHeader(204)
	return true
}

var openFolder = func(string) bool { return false }

// extractFinished unpacks a verified download. The archive is only deleted
// after full success, when asked for, and when nobody is seeding from it.
func extractFinished(ctx context.Context, path string) {
	jobFrom(ctx).update(func(s *nativeStatus) { s.Phase, s.Done, s.Note = "Extracting", 0, "" })
	folder, e := extractArchive(ctx, path, func(done, total int64) {
		jobFrom(ctx).update(func(s *nativeStatus) {
			s.Done = done
			if total > 0 {
				s.Total = total
			}
		})
	})
	note := ""
	switch {
	case e == context.Canceled:
		note = "Extraction stopped. The archive is untouched."
	case e != nil:
		note = "Could not extract: " + e.Error()
		writeLog("ERROR", filepath.Base(path), note)
	default:
		note = "Extracted to " + folder
		writeLog("EXTRACTED", filepath.Base(path), folder)
		if c := currentSettings(); c.DeleteArchive && !c.KeepSeeding && os.Remove(path) == nil {
			note += ". Archive deleted."
			jobFrom(ctx).update(func(s *nativeStatus) { s.File = "" })
		}
	}
	jobFrom(ctx).update(func(s *nativeStatus) { s.Note = note })
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"
)

type jobKey struct{}

// A session represents one receiver, irrespective of its number of streams.
func startReporting(client *http.Client, endpoint, id string, total int64) func(error) {
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	start := time.Now()
	phaseStart := start
	x := report{Native: true, Job: id, Total: total, ETA: -1}
	send := func(parent context.Context, terminal string) {
		job := &nativeJob
		if t, ok := client.Transport.(*route); ok {
			job = t.owner()
		}
		s := job.state()
		if t, ok := client.Transport.(*route); ok && terminal == "" && s.Phase == "Downloading" {
			t.diag.finish(false)
		}
		if s.Phase != x.Phase {
			phaseStart = time.Now()
		}
		x.Phase = s.Phase
		x.Done = min(total, s.Done)
		x.Elapsed = int64(time.Since(start).Seconds())
		x.ETA = -1
		if x.Done > 0 {
			seconds := time.Since(phaseStart).Seconds() * float64(total-x.Done) / float64(x.Done)
			if seconds < 31535999 {
				x.ETA = int64(seconds + .99)
			}
		}
		if terminal != "" {
			x.Phase = terminal
			x.ETA = 0
			if terminal == "Completed" {
				x.Done = total
			}
		}
		x.Seq++
		b, _ := json.Marshal(x)
		timeout, c := context.WithTimeout(parent, 2500*time.Millisecond)
		defer c()
		req, err := http.NewRequestWithContext(timeout, "POST", endpoint, bytes.NewReader(b))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		if resp, e := client.Do(req); e == nil {
			resp.Body.Close()
		}
	}
	go func() {
		defer close(finished)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			send(ctx, "")
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func(err error) {
		cancel()
		<-finished
		phase := "Completed"
		if err != nil {
			phase = "Stopped"
		}
		send(context.Background(), phase)
	}
}

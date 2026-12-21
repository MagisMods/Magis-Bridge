package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/pion/webrtc/v4"
	"io"
	"net/http"
	"sync"
	"time"
)

// The sender delivers one framed block at a time on its reliable ordered channel.
type rtcClient struct {
	pc       *webrtc.PeerConnection
	dc       *webrtc.DataChannel
	messages chan webrtc.DataChannelMessage
	done     chan struct{}
	once     sync.Once
	readMu   sync.Mutex
	id       int
}

func (c *rtcClient) closed() { c.once.Do(func() { close(c.done) }) }
func (c *rtcClient) close()  { c.closed(); c.pc.Close() }
func dialRTC(ctx context.Context, client *http.Client, base string) (*rtcClient, error) {
	ctx, cancel := context.WithTimeout(ctx, 13*time.Second)
	defer cancel()
	var settings webrtc.SettingEngine
	if testAdapter != nil {
		settings.SetNet(testAdapter)
		settings.SetIncludeLoopbackCandidate(true)
	}
	settings.SetSTUNGatherTimeout(1500 * time.Millisecond)
	pc, e := webrtc.NewAPI(webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{ICEServers: []webrtc.ICEServer{{URLs: []string{stunEndpoint}}}})
	if e != nil {
		return nil, e
	}
	c := &rtcClient{pc: pc, done: make(chan struct{}), messages: make(chan webrtc.DataChannelMessage, 32)}
	ok := false
	defer func() {
		if !ok {
			c.close()
		}
	}()
	c.dc, e = pc.CreateDataChannel("blocks", nil)
	if e != nil {
		return nil, e
	}
	open := make(chan struct{})
	c.dc.OnOpen(func() { close(open) })
	c.dc.OnClose(c.closed)
	c.dc.OnMessage(func(m webrtc.DataChannelMessage) {
		select {
		case c.messages <- m:
		case <-c.done:
		}
	})
	offer, e := pc.CreateOffer(nil)
	if e != nil {
		return nil, e
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if e = pc.SetLocalDescription(offer); e != nil {
		return nil, e
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-gathered:
	}
	data, _ := json.Marshal(pc.LocalDescription())
	req, e := http.NewRequestWithContext(ctx, "POST", base+"rtc", bytes.NewReader(data))
	if e != nil {
		return nil, e
	}
	req.Header.Set("X-Magis-Direct", "1")
	req.Header.Set("Content-Type", "application/json")
	res, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	var answer webrtc.SessionDescription
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(&answer) != nil {
		return nil, fmt.Errorf("WebRTC unavailable")
	}
	if e = pc.SetRemoteDescription(answer); e != nil {
		return nil, e
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-open:
		ok = true
		return c, nil
	}
}
func (c *rtcClient) read(req *http.Request) (*http.Response, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	ctx := req.Context()
	tm, _ := ctx.Value(timingsKey{}).(*timings)
	idle := time.NewTimer(idleTimeout)
	defer idle.Stop()
	c.id++
	q := requestBlock{ID: c.id, Path: "data", Job: req.Header.Get("X-Magis-Job")}
	if _, e := fmt.Sscanf(req.Header.Get("Range"), "bytes=%d-%d", &q.Start, &q.End); e != nil {
		return nil, e
	}
	data, _ := json.Marshal(q)
	if e := c.dc.SendText(string(data)); e != nil {
		return nil, e
	}
	var b []byte
	var h blockReply
	var first time.Time
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.done:
			return nil, io.EOF
		case <-idle.C:
			return nil, fmt.Errorf("peer stopped sending")
		case m := <-c.messages:
			if b != nil {
				if e := receiveWait(ctx, len(m.Data)); e != nil {
					return nil, e
				}
			}
			idle.Reset(idleTimeout)
			if tm != nil && tm.touch != nil {
				tm.touch()
			}
			if b == nil {
				first = time.Now()
				if !m.IsString || json.Unmarshal(m.Data, &h) != nil || h.Error || h.ID != q.ID || h.Length != int(q.End-q.Start+1) || h.Length > chunkSize || h.Length <= 0 || h.Codec != "" {
					return nil, fmt.Errorf("invalid peer response")
				}
				b = make([]byte, 0, h.Length)
				continue
			}
			if m.IsString || len(m.Data) > h.Length-len(b) {
				return nil, fmt.Errorf("invalid frame")
			}
			b = append(b, m.Data...)
			if len(b) == h.Length {
				headers := http.Header{}
				headers.Set("Content-Range", h.Range)
				return &http.Response{StatusCode: 206, Request: req, Header: headers, ContentLength: int64(len(b)), Body: &rtcBody{ReadCloser: io.NopCloser(bytes.NewReader(b)), transfer: time.Since(first)}}, nil
			}
		}
	}
}

type rtcBody struct {
	io.ReadCloser
	transfer time.Duration
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/pion/webrtc/v4"
	"time"
)

func (p *publication) webAnswer(ctx context.Context, d *json.Decoder) (any, error) {
	var offer webrtc.SessionDescription
	if d.Decode(&offer) != nil || offer.Type != webrtc.SDPTypeOffer {
		return nil, fmt.Errorf("offer")
	}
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
	ok := false
	defer func() {
		if !ok {
			pc.Close()
		}
	}()
	life, stop := context.WithCancel(context.Background())
	defer func() {
		if !ok {
			stop()
		}
	}()
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			stop()
		}
	})
	requests := make(chan requestBlock, 12)
	channel := make(chan *webrtc.DataChannel, 1)
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() != "blocks" {
			dc.Close()
			return
		}
		dc.OnClose(stop)
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			var q requestBlock
			if len(msg.Data) > 1024 || json.Unmarshal(msg.Data, &q) != nil {
				stop()
				return
			}
			q.Compress = false
			select {
			case requests <- q:
			default:
				stop()
			}
		})
		select {
		case channel <- dc:
		default:
			stop()
		}
	})
	if e = pc.SetRemoteDescription(offer); e != nil {
		return nil, e
	}
	answer, e := pc.CreateAnswer(nil)
	if e != nil {
		return nil, e
	}
	done := webrtc.GatheringCompletePromise(pc)
	if e = pc.SetLocalDescription(answer); e != nil {
		return nil, e
	}
	select {
	case <-done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	ok = true
	go func() {
		defer func() { stop(); pc.Close(); p.endSession() }()
		var dc *webrtc.DataChannel
		limit := &peerThrottle{}
		release := func() {}
		defer func() { release() }()
		select {
		case dc = <-channel:
		case <-time.After(20 * time.Second):
			return
		case <-life.Done():
			return
		}
		for {
			select {
			case <-life.Done():
				return
			case <-time.After(2 * time.Minute):
				return
			case q := <-requests:
				release = p.track.admit(life, q.Job, q.Start)
				h, b := p.block(life, q, "WebRTC")
				hdr, _ := json.Marshal(h)
				if dc.SendText(string(hdr)) != nil {
					return
				}
				start := time.Now()
				for len(b) > 0 {
					for dc.BufferedAmount() > 1<<20 {
						if life.Err() != nil || p.stopped.Load() || time.Since(start) > idleTimeout {
							return
						}
						time.Sleep(4 * time.Millisecond)
					}
					n := min(len(b), 16384)
					if sendWait(life, limit, n) != nil {
						return
					}
					start = time.Now()
					if p.stopped.Load() || dc.Send(b[:n]) != nil {
						return
					}
					sent.Add(int64(n))
					p.uploaded.Add(int64(n))
					b = b[n:]
				}
				release()
				release = func() {}
			}
		}
	}()
	return pc.LocalDescription(), nil
}

package main

import (
	"context"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"
)

var peerPath = func(context.Context, *url.URL) *http.Transport { return nil }

type route struct {
	peer   *http.Transport
	job    *downloadJob
	paths  paths
	diag   diagnostics
	failed atomic.Bool
	size   int64 // full size of the current download
	parts  bool  // the sender accepts part of a piece
}

func (r *route) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Range") != "" {
		if res, e := r.directResponse(req); res != nil || e != nil {
			return res, e
		}
	}
	req = withAuth(req)
	if r.peer != nil && !r.failed.Load() {
		resp, err := r.peer.RoundTrip(req)
		if err == nil {
			return resp, nil
		}
		if req.Context().Err() != nil {
			return nil, err
		}
		r.peer.CloseIdleConnections()
		r.failed.Store(true)
		if r.paths.quic.Load() == nil && r.paths.rtc.Load() == nil {
			r.fallback()
		}
	}
	return http.DefaultTransport.RoundTrip(req)
}
func chooseRoute(ctx context.Context, u *url.URL) *route {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r := &route{peer: peerPath(ctx, u), job: jobFrom(ctx)}
	r.owner().update(func(s *nativeStatus) {
		s.Route = "HTTPS"
		if r.peer != nil && !r.failed.Load() {
			s.Route = "Tailscale peer"
		}
	})
	return r
}

// owner is the download this route belongs to.
func (r *route) owner() *downloadJob {
	if r.job == nil {
		return &nativeJob
	}
	return r.job
}

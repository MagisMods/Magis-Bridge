package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"tailscale.com/ipn"
	"tailscale.com/tsnet"
	"time"
)

var node *tsnet.Server
var authURL = regexp.MustCompile("https://login[.]tailscale[.]com/[^ ]+")

func connect(srv *http.Server, key string) {
	dir, e := os.UserConfigDir()
	if e != nil {
		failed(srv, e)
		return
	}
	mu.Lock()
	if node == nil {
		node = &tsnet.Server{Dir: filepath.Join(dir, "MagisSend", "network"), Hostname: "magis-send", UserLogf: func(format string, args ...any) {
			msg := fmt.Sprintf(format, args...)
			fmt.Println(msg)
			if url := authURL.FindString(msg); url != "" {
				mu.Lock()
				if network.Active && network.Link == "" && !network.Approval && network.Auth != url {
					network.Auth = url
					network.Status = "Sign in to Tailscale"
					go openTailscale(url)
				}
				mu.Unlock()
			}
		}}
	}
	mu.Unlock()
	ctx, c := context.WithTimeout(context.Background(), 10*time.Minute)
	defer c()
	st, e := node.Up(ctx)
	if e != nil {
		failed(srv, e)
		return
	}
	mu.Lock()
	current := server == srv
	mu.Unlock()
	if !current {
		return
	}
	mu.Lock()
	if server == srv {
		network.Auth = ""
		srv.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
			if t, ok := c.(*tls.Conn); ok {
				c = t.NetConn()
			}
			if f, ok := c.(*ipn.FunnelConn); ok {
				return context.WithValue(ctx, remoteKey{}, f.Src.Addr().String())
			}
			return ctx
		}
		network.Status = "Setting up your link"
	}
	mu.Unlock()
	if st.Self == nil {
		failed(srv, fmt.Errorf("Tailscale is still starting. Try again."))
		return
	}
	if ipn.CheckFunnelAccess(443, st.Self) != nil || len(st.CertDomains) == 0 {
		lc, err := node.LocalClient()
		if err != nil {
			failed(srv, err)
			return
		}
		info, err := lc.QueryFeature(ctx, "funnel")
		if err != nil || info == nil || (!info.Complete && info.URL == "") {
			failed(srv, fmt.Errorf("Ask your Tailscale administrator to enable HTTPS and Funnel for Magis Bridge, then retry."))
			return
		}
		if !info.Complete {
			mu.Lock()
			if server != srv {
				mu.Unlock()
				return
			}
			network.Approval = true
			network.Auth = info.URL
			network.Status = "Approve sharing in Tailscale"
			mu.Unlock()
			openTailscale(info.URL)
		}
		for {
			select {
			case <-ctx.Done():
				failed(srv, fmt.Errorf("Approval timed out. Try again."))
				return
			case <-time.After(2 * time.Second):
			}
			mu.Lock()
			ok := server == srv
			mu.Unlock()
			if !ok {
				return
			}
			st, err = lc.StatusWithoutPeers(ctx)
			if err == nil && st.Self != nil && len(st.CertDomains) > 0 && ipn.CheckFunnelAccess(443, st.Self) == nil {
				break
			}
		}
	}
	ln, e := node.ListenFunnel("tcp", ":443")
	if e != nil {
		failed(srv, fmt.Errorf("%v. Check HTTPS and Funnel permissions at https://tailscale.com/docs/features/tailscale-funnel", e))
		return
	}
	mu.Lock()
	if server != srv {
		mu.Unlock()
		ln.Close()
		return
	}
	network.Auth = ""

	go func() {
		for {
			mu.Lock()
			active := server == srv
			mu.Unlock()
			if !active {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			online := false
			if lc, err := node.LocalClient(); err == nil {
				if status, err := lc.StatusWithoutPeers(ctx); err == nil && status.Self != nil {
					online = status.BackendState == "Running" && status.Self.Online && ipn.CheckFunnelAccess(443, status.Self) == nil
				}
			}
			cancel()
			mu.Lock()
			if server == srv {
				network.Online = online
			}
			mu.Unlock()
			if online && windowHidden.Load() {
				time.Sleep(26 * time.Second) // stable, and nobody is looking
			}
			time.Sleep(4 * time.Second)
		}
	}()
	network.Link = "https://" + st.CertDomains[0] + "/"
	network.Status = "Ready"
	mu.Unlock()
	failed(srv, srv.Serve(ln))
}

func init() {
	peerPath = func(ctx context.Context, u *url.URL) *http.Transport {
		mu.Lock()
		n := node
		mu.Unlock()
		if n == nil || (u.Port() != "" && u.Port() != "443") {
			return nil
		}
		lc, e := n.LocalClient()
		if e != nil {
			return nil
		}
		st, e := lc.Status(ctx)
		if e != nil || st.BackendState != "Running" {
			return nil
		}
		for _, p := range st.Peer {
			if !strings.EqualFold(strings.TrimSuffix(p.DNSName, "."), u.Hostname()) || len(p.TailscaleIPs) == 0 {
				continue
			}
			target := net.JoinHostPort(p.TailscaleIPs[0].String(), "443")
			return &http.Transport{DialContext: func(c context.Context, _, _ string) (net.Conn, error) {
				c, cancel := context.WithTimeout(c, 5*time.Second)
				defer cancel()
				return n.Dial(c, "tcp", target)
			}, TLSHandshakeTimeout: 6 * time.Second, ResponseHeaderTimeout: 20 * time.Second, IdleConnTimeout: 30 * time.Second}
		}
		return nil
	}
}

func init() {
	tailnetPacket = func() (net.PacketConn, error) {
		mu.Lock()
		n := node
		mu.Unlock()
		if n == nil {
			return nil, fmt.Errorf("Tailscale is not connected")
		}
		v4, _ := n.TailscaleIPs()
		if !v4.IsValid() {
			return nil, fmt.Errorf("Tailscale is not connected")
		}
		return n.ListenPacket("udp4", net.JoinHostPort(v4.String(), "0"))
	}
}

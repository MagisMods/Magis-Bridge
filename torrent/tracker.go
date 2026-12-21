package torrent

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

type Announce struct {
	InfoHash                   Hash
	PeerID                     [20]byte
	Port                       uint16
	Uploaded, Downloaded, Left int64
	Event                      string // started, completed, stopped or empty
	Want                       int
}
type Reply struct {
	Interval          time.Duration
	Seeders, Leechers int
	Peers             []netip.AddrPort
}

var trackerHTTP = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if len(via) > 3 || r.URL.Scheme != "http" && r.URL.Scheme != "https" {
		return errors.New("redirect refused")
	}
	return nil
}}

// AnnounceTo asks one tracker for peers.
func AnnounceTo(ctx context.Context, tracker string, a Announce) (Reply, error) {
	if !validTracker(tracker) {
		return Reply{}, errors.New("invalid tracker")
	}
	if strings.HasPrefix(tracker, "udp:") {
		return announceUDP(ctx, tracker, a)
	}
	u, _ := url.Parse(tracker)
	q := url.Values{"info_hash": {string(a.InfoHash[:])}, "peer_id": {string(a.PeerID[:])}, "port": {fmt.Sprint(a.Port)}, "uploaded": {fmt.Sprint(a.Uploaded)}, "downloaded": {fmt.Sprint(a.Downloaded)}, "left": {fmt.Sprint(a.Left)}, "compact": {"1"}, "numwant": {fmt.Sprint(a.Want)}}
	if a.Event != "" {
		q.Set("event", a.Event)
	}
	if u.RawQuery != "" { // private trackers keep a passkey here
		u.RawQuery += "&"
	}
	u.RawQuery += q.Encode()
	r, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return Reply{}, e
	}
	r.Header.Set("User-Agent", "MagisBridge")
	res, e := trackerHTTP.Do(r)
	if e != nil {
		var x *url.Error
		if errors.As(e, &x) { // the address can contain a passkey
			e = x.Err
		}
		return Reply{}, fmt.Errorf("tracker unreachable: %w", e)
	}
	defer res.Body.Close()
	b, e := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if e != nil {
		return Reply{}, e
	}
	v, _, e := decode(b)
	m, ok := v.(map[string]any)
	if e != nil || !ok {
		return Reply{}, errors.New("invalid tracker answer")
	}
	if s := str(m, "failure reason"); s != "" {
		return Reply{}, fmt.Errorf("tracker refused: %.200q", s)
	}
	out := Reply{Interval: interval(num(m, "interval")), Seeders: int(max(0, num(m, "complete"))), Leechers: int(max(0, num(m, "incomplete")))}
	out.Peers = append(compact(str(m, "peers"), 4), compact(str(m, "peers6"), 16)...)
	if list, ok := m["peers"].([]any); ok {
		for _, x := range list[:min(len(list), 500)] {
			d, _ := x.(map[string]any)
			ip, e := netip.ParseAddr(str(d, "ip"))
			if p := num(d, "port"); e == nil && p > 0 && p < 65536 {
				out.Peers = append(out.Peers, netip.AddrPortFrom(ip.Unmap(), uint16(p)))
			}
		}
	}
	return out, nil
}
func interval(n int64) time.Duration {
	return time.Duration(min(max(n, 60), 7200)) * time.Second
}
func compact(s string, size int) (out []netip.AddrPort) {
	for len(s) >= size+2 && len(out) < 500 {
		ip, _ := netip.AddrFromSlice([]byte(s[:size]))
		if p := binary.BigEndian.Uint16([]byte(s[size:])); p != 0 {
			out = append(out, netip.AddrPortFrom(ip.Unmap(), p))
		}
		s = s[size+2:]
	}
	return
}

var udpWait = 5 * time.Second

func announceUDP(ctx context.Context, tracker string, a Announce) (Reply, error) {
	u, _ := url.Parse(tracker)
	var d net.Dialer
	c, e := d.DialContext(ctx, "udp", u.Host)
	if e != nil {
		return Reply{}, e
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	// ask sends a request and waits for the answer that carries its number.
	ask := func(action uint32, build func(tx uint32) []byte, least int) ([]byte, error) {
		b := make([]byte, 4096)
		for try := range 3 {
			var r [4]byte
			rand.Read(r[:])
			tx := binary.BigEndian.Uint32(r[:])
			if _, e := c.Write(build(tx)); e != nil {
				return nil, e
			}
			c.SetReadDeadline(time.Now().Add(udpWait << try))
			for {
				n, e := c.Read(b)
				if e != nil {
					break
				}
				if n < 8 || binary.BigEndian.Uint32(b[4:]) != tx {
					continue
				}
				if got := binary.BigEndian.Uint32(b); got == 3 {
					return nil, fmt.Errorf("tracker refused: %.200q", b[8:n])
				} else if got == action && n >= least {
					return b[:n], nil
				}
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		return nil, errors.New("tracker did not answer")
	}
	b, e := ask(0, func(tx uint32) []byte {
		p := binary.BigEndian.AppendUint64(nil, 0x41727101980)
		return binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(p, 0), tx)
	}, 16)
	if e != nil {
		return Reply{}, e
	}
	id := binary.BigEndian.Uint64(b[8:])
	var key [4]byte
	rand.Read(key[:])
	event := map[string]uint32{"completed": 1, "started": 2, "stopped": 3}[a.Event]
	b, e = ask(1, func(tx uint32) []byte {
		p := binary.BigEndian.AppendUint64(nil, id)
		p = binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(p, 1), tx)
		p = append(append(p, a.InfoHash[:]...), a.PeerID[:]...)
		for _, n := range []int64{a.Downloaded, a.Left, a.Uploaded} {
			p = binary.BigEndian.AppendUint64(p, uint64(n))
		}
		p = binary.BigEndian.AppendUint32(p, event)
		p = append(binary.BigEndian.AppendUint32(p, 0), key[:]...)
		p = binary.BigEndian.AppendUint32(p, uint32(int32(a.Want)))
		return binary.BigEndian.AppendUint16(p, a.Port)
	}, 20)
	if e != nil {
		return Reply{}, e
	}
	size := 4
	if x, ok := c.RemoteAddr().(*net.UDPAddr); ok && x.IP.To4() == nil {
		size = 16
	}
	return Reply{interval(int64(binary.BigEndian.Uint32(b[8:]))), int(binary.BigEndian.Uint32(b[16:])), int(binary.BigEndian.Uint32(b[12:])), compact(string(b[20:]), size)}, nil
}

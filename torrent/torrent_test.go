package torrent

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sample(t testing.TB) (root string, tor *Torrent, raw []byte) {
	root = filepath.Join(t.TempDir(), "Game")
	g := rand.NewChaCha8([32]byte{7})
	for name, n := range map[string]int{"a.bin": 300001, "sub/b.bin": 70000, "sub/empty.txt": 0, "z.bin": 1 << 20} {
		p := filepath.Join(root, name)
		os.MkdirAll(filepath.Dir(p), 0700)
		b := make([]byte, n)
		g.Read(b)
		if e := os.WriteFile(p, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	tor, raw, e := Create(root, 32<<10, []string{"http://tracker.example/announce"}, false)
	if e != nil {
		t.Fatal(e)
	}
	return
}
func same(t *testing.T, a, b string) {
	t.Helper()
	filepath.WalkDir(a, func(p string, d os.DirEntry, _ error) error {
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(a, p)
		x, _ := os.ReadFile(p)
		y, e := os.ReadFile(filepath.Join(b, rel))
		if e != nil || !bytes.Equal(x, y) {
			t.Fatal(rel, "differs", e)
		}
		return nil
	})
}
func seeder(t *testing.T, ctx context.Context, tor *Torrent, dir string) netip.AddrPort {
	st, e := OpenStorage(&tor.Info, dir, false)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { st.Close() })
	s := NewSession(tor, st)
	if s.Check(ctx); s.Left() != 0 {
		t.Fatal("seed is incomplete")
	}
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	go s.Serve(ctx, l)
	return netip.MustParseAddrPort(l.Addr().String())
}

func TestDownload(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	root, tor, _ := sample(t)
	a, b := seeder(t, ctx, tor, filepath.Dir(root)), seeder(t, ctx, tor, filepath.Dir(root))
	// One peer that sends rubbish must not spoil the download.
	bad, _ := net.Listen("tcp4", "127.0.0.1:0")
	defer bad.Close()
	go func() {
		c, e := bad.Accept()
		if e != nil {
			return
		}
		w, _, _, e := handshake(c, nil, func(Hash) bool { return true }, [20]byte{9})
		if e != nil {
			return
		}
		full := newBits(len(tor.Pieces))
		for i := range tor.Pieces {
			full.set(i)
		}
		w.send(msgBitfield, full)
		w.send(msgUnchoke)
		w.w.Flush()
		for {
			id, q, ok, e := w.read(maxMessage)
			if e != nil {
				return
			}
			if ok && id == msgRequest {
				w.send(msgPiece, append([]byte(nil), q[:8]...), make([]byte, binary.BigEndian.Uint32(q[8:])))
				w.w.Flush()
			}
		}
	}()
	dir := t.TempDir()
	st, e := OpenStorage(&tor.Info, dir, true)
	if e != nil {
		t.Fatal(e)
	}
	defer st.Close()
	s := NewSession(tor, st)
	s.Check(ctx)
	s.Add(ctx, []netip.AddrPort{netip.MustParseAddrPort(bad.Addr().String()), a, b})
	select {
	case <-s.Done():
	case <-ctx.Done():
		t.Fatal(s.Progress())
	}
	same(t, root, filepath.Join(dir, "Game"))
}

func TestMetainfo(t *testing.T) {
	_, tor, raw := sample(t)
	if len(tor.Files) != 4 || tor.Length != 300001+70000+1<<20 || len(tor.Trackers) != 1 {
		t.Fatal(tor.Files, tor.Length)
	}
	m, e := ParseMagnet(tor.Magnet())
	if e != nil || m.InfoHash != tor.InfoHash || m.Name != "Game" || len(m.Trackers) != 1 {
		t.Fatal(m, e)
	}
	if again, e := ParseInfo(tor.raw); e != nil || again.InfoHash != tor.InfoHash {
		t.Fatal(e)
	}
	if _, e := Parse(raw[:len(raw)-1]); e == nil {
		t.Fatal("truncated file accepted")
	}
	info := func(files ...any) []byte {
		return encode(map[string]any{"info": map[string]any{"name": "x", "piece length": 16384, "pieces": strings.Repeat("a", 20), "files": files}})
	}
	file := func(n int, path ...any) any { return map[string]any{"length": n, "path": path} }
	for name, b := range map[string][]byte{
		"parent":      info(file(5, "..", "evil")),
		"absolute":    info(file(5, "/etc")),
		"drive":       info(file(5, "C:")),
		"device":      info(file(5, "con.txt")),
		"case":        info(file(5, "A"), file(5, "a")),
		"file as dir": info(file(5, "a"), file(5, "a", "b")),
		"negative":    info(file(-5, "a")),
		"too big":     info(file(50000, "a")),
		"no path":     info(file(5)),
	} {
		if _, e := Parse(b); e == nil {
			t.Fatal("accepted:", name)
		}
	}
	if _, e := Parse(info(file(5, "ok"))); e != nil {
		t.Fatal(e)
	}
	v2 := encode(map[string]any{"info": map[string]any{"name": "x", "piece length": 16384, "meta version": 2}})
	if _, e := Parse(v2); e != ErrV2 {
		t.Fatal(e)
	}
}

// The example values printed in BEP 3.
func TestBencode(t *testing.T) {
	for in, ok := range map[string]bool{"4:spam": true, "i3e": true, "i-3e": true, "i0e": true, "l4:spam4:eggse": true, "d3:cow3:moo4:spam4:eggse": true,
		"i-0e": false, "i03e": false, "5:spam": false, "d4:spam4:eggs3:cow3:mooe": false, "i3": false, "": false, "i3ei4e": false, "99999999999:": false} {
		v, _, e := decode([]byte(in))
		if (e == nil) != ok {
			t.Fatal(in, e)
		}
		if ok && string(encode(v)) != in {
			t.Fatal(in, v)
		}
	}
}

func TestStorageStaysInside(t *testing.T) {
	_, tor, _ := sample(t)
	dir, outside := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(dir, "Game"), 0700)
	if os.Symlink(outside, filepath.Join(dir, "Game", "sub")) != nil {
		t.Skip("no symlinks here")
	}
	s, _ := OpenStorage(&tor.Info, dir, true)
	defer s.Close()
	s.Finish()
	if x, _ := os.ReadDir(outside); len(x) > 0 {
		t.Fatal("wrote through a link")
	}
	if s.Write(0, make([]byte, tor.PieceLength)) == nil {
		t.Fatal("bad piece written")
	}
}

func TestTrackers(t *testing.T) {
	_, tor, _ := sample(t)
	peers := string([]byte{10, 0, 0, 1, 0x1a, 0xe1, 10, 0, 0, 2, 0, 0}) // the second has no port
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("info_hash") != string(tor.InfoHash[:]) || r.URL.Query().Get("key") != "secret" {
			w.Write(encode(map[string]any{"failure reason": "unknown torrent"}))
			return
		}
		w.Write(encode(map[string]any{"interval": 1800, "complete": 3, "incomplete": 4, "peers": peers}))
	}))
	defer web.Close()
	a := Announce{InfoHash: tor.InfoHash, Port: 6881, Left: 5, Event: "started", Want: 50}
	r, e := AnnounceTo(context.Background(), web.URL+"/announce?key=secret", a)
	if e != nil || len(r.Peers) != 1 || r.Peers[0].String() != "10.0.0.1:6881" || r.Seeders != 3 || r.Interval != 30*time.Minute {
		t.Fatal(r, e)
	}
	if _, e = AnnounceTo(context.Background(), web.URL+"/announce", a); e == nil || !strings.Contains(e.Error(), "unknown torrent") {
		t.Fatal(e)
	}
	web.Close()
	if _, e = AnnounceTo(context.Background(), web.URL+"/announce?key=secret", a); e == nil || strings.Contains(e.Error(), "secret") {
		t.Fatal("passkey shown in an error:", e)
	}
	u, e := net.ListenPacket("udp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer u.Close()
	old := udpWait
	udpWait = 50 * time.Millisecond
	defer func() { udpWait = old }()
	go func() {
		b := make([]byte, 2048)
		for n := 0; ; n++ {
			c, from, e := u.ReadFrom(b)
			if e != nil {
				return
			}
			if n == 0 {
				continue // lose the first packet
			}
			action, tx := binary.BigEndian.Uint32(b[8:]), b[12:16]
			out := append(binary.BigEndian.AppendUint32(nil, action), tx...)
			if action == 0 {
				u.WriteTo(append(out, "12345678"...), from)
			} else if c == 98 && string(b[:8]) == "12345678" && bytes.Equal(b[16:36], tor.InfoHash[:]) {
				out = append(out, 0, 0, 7, 8, 0, 0, 0, 4, 0, 0, 0, 3)
				u.WriteTo(append(out, peers...), from)
			}
		}
	}()
	r, e = AnnounceTo(context.Background(), "udp://"+u.LocalAddr().String()+"/announce", a)
	if e != nil || len(r.Peers) != 1 || r.Seeders != 3 || r.Leechers != 4 {
		t.Fatal(r, e)
	}
}

func FuzzParse(f *testing.F) {
	_, _, raw := sample(f)
	f.Add(raw)
	f.Add([]byte("d4:infod4:name1:x12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaa6:lengthi5eee"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if v, _, e := decode(b); e == nil && !bytes.Equal(encode(v), b) {
			t.Fatal("not canonical")
		}
		if x, e := Parse(b); e == nil {
			n := int64(0)
			for i := range x.Pieces {
				n += x.PieceSize(i)
			}
			if n != x.Length {
				t.Fatal("pieces do not cover the content")
			}
		}
		ParseMagnet(string(b))
		ParseMagnet("magnet:?" + string(b))
	})
}

// Any bytes from a peer may end the connection but must not crash.
func FuzzPeer(f *testing.F) {
	root, tor, _ := sample(f)
	st, _ := OpenStorage(&tor.Info, filepath.Dir(root), false)
	f.Cleanup(func() { st.Close() }) // Windows cannot delete open files
	f.Add([]byte{0, 0, 0, 1, 1, 0, 0, 0, 5, 4, 0, 0, 0, 1})
	f.Add([]byte{0, 0, 0, 1, 2, 0, 0, 0, 13, 6, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x40, 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		s := NewSession(tor, st)
		for i := range len(tor.Pieces) / 2 {
			s.have.set(i)
			s.count++
		}
		x, y := net.Pipe()
		go func() {
			fmt.Fprint(y, protocol+"\x00\x00\x00\x00\x00\x00\x00\x00"+string(tor.InfoHash[:])+strings.Repeat("p", 20))
			go func() { y.Write(b); time.Sleep(2 * time.Millisecond); y.Close() }()
			buf := make([]byte, 4096)
			for {
				if _, e := y.Read(buf); e != nil {
					return
				}
			}
		}()
		s.run(context.Background(), x, false)
	})
}

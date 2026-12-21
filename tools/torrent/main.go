// Command torrent tries the separate torrent engine from a terminal:
//
//	torrent create <file or folder> <out.torrent> [tracker]
//	torrent info <file.torrent>
//	torrent get <file.torrent> <folder> [ip:port ...]
//	torrent seed <file.torrent> <folder> <port>
package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"time"

	"magis/torrent"
)

func main() {
	log.SetFlags(0)
	a := os.Args[1:]
	if len(a) < 2 {
		log.Fatal("Use: torrent create|info|get|seed ...")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if a[0] == "create" && len(a) >= 3 {
		t, b, e := torrent.Create(a[1], 1<<20, a[3:], false)
		if e == nil {
			e = os.WriteFile(a[2], b, 0600)
		}
		if e != nil {
			log.Fatal(e)
		}
		fmt.Println(t.Magnet())
		return
	}
	b, e := os.ReadFile(a[1])
	if e != nil {
		log.Fatal(e)
	}
	t, e := torrent.Parse(b)
	if e != nil {
		log.Fatal(e)
	}
	fmt.Printf("%s\n%d files, %.2f MB, %d pieces, hash %s\n", t.Name, len(t.Files), float64(t.Length)/1e6, len(t.Pieces), t.InfoHash)
	if a[0] == "info" || len(a) < 3 {
		return
	}
	st, e := torrent.OpenStorage(&t.Info, a[2], a[0] == "get")
	if e != nil {
		log.Fatal(e)
	}
	defer st.Close()
	s := torrent.NewSession(t, st)
	if e = s.Check(ctx); e != nil {
		log.Fatal(e)
	}
	switch {
	case a[0] == "seed" && len(a) == 4:
		l, e := net.Listen("tcp", ":"+a[3])
		if e != nil {
			log.Fatal(e)
		}
		fmt.Println("Seeding on", l.Addr())
		s.Serve(ctx, l)
	case a[0] == "get":
		var peers []netip.AddrPort
		for _, x := range a[3:] {
			p, e := netip.ParseAddrPort(x)
			if e != nil {
				log.Fatal(e)
			}
			peers = append(peers, p)
		}
		q := torrent.Announce{InfoHash: t.InfoHash, Port: 6881, Left: s.Left(), Event: "started", Want: 50}
		copy(q.PeerID[:], "-MB0100-terminaltool")
		for _, tier := range t.Trackers {
			for _, x := range tier {
				if r, e := torrent.AnnounceTo(ctx, x, q); e != nil {
					fmt.Println("Tracker:", e)
				} else {
					fmt.Println("Tracker returned", len(r.Peers), "peers")
					peers = append(peers, r.Peers...)
				}
			}
		}
		for {
			s.Add(ctx, peers)
			select {
			case <-s.Done():
				fmt.Println("Complete and verified")
				return
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
				n, all := s.Progress()
				fmt.Printf("%d of %d pieces\n", n, all)
			}
		}
	}
}

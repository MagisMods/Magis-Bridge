# Torrent engine

Separate from the app: package `torrent/`, test tool `tools/torrent`, workflow `.github/workflows/torrent.yml`. MagisBridge.exe does not include it. It is original code written from the public BitTorrent documents and uses only Go's standard library. Do not copy code from other clients.

## Stage 1: core (done)
- [x] Read and write torrent files, strict and fuzzed. Unsafe file names are refused
- [x] Create torrents from a file or folder. Read magnet links
- [x] Files stay inside the chosen folder, also with links on disk. Each piece is checked before it is saved
- [x] HTTP, HTTPS and UDP trackers
- [x] TCP peers: download, seed, resume by rechecking, rarest piece first, leave out peers that send bad data
- [x] 35 MB traded with libtorrent 2.1 in both directions on one PC, identical results

Try it: `go run ./tools/torrent create|info|get|seed`

## Stage 2: everyday downloads
- [ ] Metadata from magnet links (BEP 9 and 10), peer exchange, DHT. Private torrents must use none of these
- [ ] Fair upload slots, keep-alives, saved progress, speed limits shared with the app
- [ ] Choose files, priorities, tracker tiers and repeat announces

## Stage 3: compatibility
- [ ] v2 and hybrid torrents (hybrids already work through v1), encryption, µTP, IPv6, web seeds
- [ ] Tests against qBittorrent, Transmission and others over real networks

## Stage 4: join the app
- [ ] Bridging - Torrent page, .torrent and magnet links in Windows, updated Terms
- [ ] Share verified pieces between a torrent and a Bridge swarm only when the user asks for it

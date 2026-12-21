# Magis Bridge v1.5.2-beta

Private swarm and networking milestone. See REMAINING_FEATURES.md for status.

## Where things are
- limits.go: network settings, rate limits, gaming governor, speed sampling
- lanes.go: parallel QUIC lanes and their tuner
- tracker.go: peer discovery and offer relay on the sender's link
- peerlink.go: pinned QUIC connections between peers, piece serving
- swarm.go: swarm membership, connection upkeep, quarantine
- schedule.go: piece selection and the swarm download
- priority.go: fastest-uploader ranking and the sender's piece queue
- backup.go: backup meeting points, links with backups, rejoin records
- peerlanes.go: extra connections between members
- repair.go: loss repair. adapters.go: network adapter choice
- delta.go: content chunks and rebuilding
- helper.go: HTTPS relay between swarm members
- safety.go: rules for names from other people
- install.go, tools/release: signed updates, rollback and signing tool
- queue.go, extract.go, version.go, inspect.go, scancache.go, awake.go: app features
- store.go: verified piece map and checkpoints
- seeds.go: continued seeding and seeding existing files
- revoked.go: hashes of removed links
- jobs.go: one downloadJob per download, bandwidth priorities. `jobFrom(ctx)` finds the current one
- access.go: link passwords, expiry, guess limits. extras.go: files added to a running link
- identity.go: signatures, people list, backup. directory.go: public listings
- power.go, power_windows.go: energy modes. In ui.html, `heartbeat` is the only polling timer and `setAsleep` stops it
- torrent/, tools/torrent: separate engine, not imported by the app
- native.go: singleTransfer is the original in-order path

## Rollback
Turn off "Use private swarm" to use the original path. Older versions can resume a partial download; they rehash it and ignore the .map file beside it.

## Emulated results (100 Mbps UDP links, Linux, not real networks)
- Three downloads from a 24 Mbps sender, 101 MB each: 101 s without swarm, 58 to 70 s with swarm
- Sender uploaded 1.7 to 2.1 copies instead of 3
- QUIC at 60 ms RTT and 0.5% loss: 3.7 Mbps on one connection, 12.2 Mbps average with lanes including tuning
- QUIC without loss: about 91 Mbps, unchanged

- Fastest first (24 Mbps sender, one 200 Mbps and two 10 Mbps uploaders, 201 MB): last finish 123 to 126 s before, 104 to 109 s after. Sender copies 1.83 to 1.88 before, 1.54 to 1.62 after

## v1.4.0 trials (emulated 100 Mbps link shared by all connections)
| Case | Before | After |
|---|---|---|
| Direct, 60 ms, 0.5% loss | about 10 Mbps | 36 to 46 Mbps including tuning |
| Direct, 60 ms, no loss | 88 Mbps | 87 Mbps |
| 60 and 40 Mbps adapters | 53 Mbps | 76 to 79 Mbps including tuning |
| Member link, 0.5% loss | 25 Mbps with repair alone | 32 Mbps with extra connections |
| 40 MB file with data inserted near the front | 100% downloaded | 2 to 3.5% downloaded |

Earlier lane figures used an emulator that gave each connection its own link, so do not compare them with these. Run the trials with `NETBASE=1 go test -v -run Trials -timeout 30m .`

## v1.5.0 compute use (this Linux machine, alternating old and new builds)
| Case | v1.4.0 | v1.5.0 |
|---|---|---|
| Open window, idle | 19 to 28% of one core | 0.5 to 1.3% |
| Hidden window, idle | kept redrawing | 0.4% |
| Direct (QUIC) transfer | 12.9 CPU seconds per GB at 128 MB/s | 11.4 at 143 MB/s |
| HTTPS transfer | 4.2 at 320 MB/s | 4.1 at 331 MB/s |

Both ends run in one process, so one PC pays roughly half. Repeat with `CPUCOST=1 KINDS="random text" PATHS="https quic swarm" go test -v -run TestCPUCost .` on Linux.

On Windows the app asks not to be slowed down while data moves, even when hidden, and asks for efficiency mode when hidden and idle. This has not been measured on Windows.

Swarm stall fix: 84 MB between two members with 0.4% loss and three connections cut on purpose took a median of 43 to 55 s before and 9.5 s after.

Large transfer: 21.47 GB on one PC, stopped at 10.8 GB and resumed, 21.49 GB received, 362 MB peak memory. Repeat with `LARGEGB=20 go test -v -run TestHugeTransfer -timeout 60m .`

## Next
Follow SIGNING.md, then trial on Windows between two separate networks with disposable files, then joining while the sender is offline.

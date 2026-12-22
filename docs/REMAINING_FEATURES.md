# Magis Bridge v1.6.2-beta — remaining checklist

## Implemented in v1.1.1
- [x] Networking menu session totals, download progress and last sample time
- [x] Contribution search, graph CSV copy and clear history
- [x] Persist graph display preferences and aggregate 60-second graph history
- [x] Shared-file favorites and favorites filter
- [x] History event filtering and copy
- [x] Bounded errorlog.txt with previous-file rotation and viewer
- [x] Browser folder-first saving, visible destination, smaller ZIP action and scrollable file list
- [x] Receiver append-only polling and conditional scroll-follow
- [x] Windows x64 cross-build and Linux tests

## Private swarm and networking (v1.2.0 and v1.2.1-preview)

Tested means automated tests on Linux over loopback or an emulated link. Nothing here has run on Windows or on real networks yet.

### 1. Networking baseline and transfer controls
- [x] Repeatable QUIC, WebRTC and HTTPS baselines on an emulated link: `NETBASE=1 go test -v -run Baseline -timeout 20m .`
- [ ] Repeat the baselines across two independent real networks
- [x] Upload, download and per-person limits on every route, including browser downloads
- [x] Gaming mode: backs off when QUIC delay rises. Routes without a delay reading hold half of the observed peak
- [x] Parallel QUIC lanes (1 to 8), kept only when throughput rises by an eighth. Requires a v1.2.0 sender
- [x] Inactivity timeouts replace total time limits, so capped or slow links finish
- [x] Lost QUIC connections noticed within about 20 seconds instead of 45
- [x] Network versus verified speed, and per-file graph history across restarts
- [ ] Disk, hash, CPU and RAM profiling on real hardware

### 2. Private swarm (opt-in, off by default)
- [x] Authenticated peer discovery through the share link, for the same manifest only
- [x] Multi-source pieces, bounded concurrency, duplicate prevention, rarest-first and endgame
- [x] Verified partial seeding, per-peer totals, two pieces per peer at a time
- [x] Slow, lost and corrupt peer handling. A peer sending a bad piece is blocked for that transfer
- [x] Atomic checkpoints and resume. Optional continued seeding across restarts
- [x] Transfer completes with the sender offline when connected peers hold all pieces
- [x] Connected peers introduce each other while the sender is offline
- [x] Pause and removal by the sender reach the swarm. Seeds stop after 72 hours without the sender
- [x] v1.2.1: fastest uploaders receive new pieces first, ranked by speeds other people measured. No request waits more than 12 seconds
- [x] v1.2.1: the sender avoids handing out the same piece twice, and peers prefer fast uploaders when choosing connections
- [x] v1.2.1: per-person speed and the fastest uploader shown in Networking
- [x] v1.3.0: people behind strict NATs can use another member's opt-in HTTPS helper

### 3. Reconstruction and acceptance
- [x] Seed existing files or folders against the original link, sharing only matching pieces
- [x] Byte-for-byte results under interruption, corruption, churn and sender loss
- [ ] 230 to 250 GB transfers and scan benchmarks

## Reliability gates
- [x] Single-source path kept as the default and fallback
- [x] Every piece verified before writing and again before serving
- [x] Bounded connections, retries, memory and per-peer bandwidth, with backoff
- [x] Atomic checkpoints. Unlisted pieces are downloaded again. Without a valid checkpoint the partial file is rehashed
- [x] Separate temporary output. Existing files are never replaced
- [x] Peer loss, sender loss, write failure, cancellation and damaged state covered by tests
- [ ] Full-disk and sleep/shutdown behavior on Windows
- [ ] Windows and WAN trials before enabling swarm by default

## Changed in v1.5.1-preview
- [x] Tests corrected for Windows: encrypted records, open files, and no Tailscale sign-in during tests. App features are unchanged

## Added in v1.5.0-preview
- [x] Up to four queued downloads at once. High, Normal and Low priority, per-download pause and progress
- [x] Link passwords and expiry, on every route including browsers, swarm members and helpers
- [x] Add files to a running link. Receivers get them without restarting. Browsers list them under "Added later"
- [x] Signed identities, trusted and blocked people, encrypted identity backup, reserved names (needs `MAGIS_OFFICIAL_KEYS`)
- [x] Opt-in public discovery without a central server: signed listings, search, hide, block, withdraw
- [x] Delta for renamed or moved files, and for an older download with another version number
- [x] Low compute use: one adaptive timer in the window, no work while hidden, reused buffers, cheaper packet handling
- [x] Fixed a stall of about 20 seconds when an extra connection between swarm members was lost
- [x] Real 20 GB transfer with a stop and resume on one PC, and bookkeeping for 250 GB
- [x] Separate torrent engine, stage 1

## Added in v1.4.0-preview
- [x] Join or rejoin while the sender is offline: helpers act as backup meeting points, and links can carry their addresses with the file's fingerprint
- [x] Tuned parallel connections between swarm members
- [x] Source numbers saved by the sender and never reused
- [x] Delta rebuilding: changed files are compared by content chunks and only the differences are downloaded
- [x] FEC trial, kept: loss repair turns on by itself when a direct connection loses packets
- [x] Multipath trial, kept as an option: Wi-Fi and Ethernet together for direct downloads
- [x] Tailscale QUIC: second choice when a direct link fails and both people share a tailnet
- [x] Failed parts of a piece are retried on another connection

## Added in v1.3.0-preview
- [x] Relay for strict routers: opt-in HTTPS helper that replaces failed direct links between swarm members
- [x] Security review and fixes (SECURITY_AUDIT.md), fuzzing of hostile input
- [x] Signed automatic updates with downgrade protection, health check, rollback and key replacement. Needs the key in SIGNING.md
- [x] Windows code signing step in GitHub Actions. Needs your certificate account
- [x] Persistent, protected download queue with ordering, pause and retry
- [x] Game version detection from version files, programs, Steam and names, with conflict prompts
- [x] Safe ZIP and TAR.ZST extraction, optional after download, optional archive deletion
- [x] Finished download choices: open folder, extract, delete, keep seeding
- [x] Check a link first: name, version, download, peak and final space
- [x] Quick resume for unchanged shares, full recheck on request
- [x] Moved or renamed location recovery, and updating a share in place under the same link
- [x] Keep the PC awake during transfers. Tray speed limits, gaming mode, download and seeding controls
- [x] Window size and position remembered
- [x] EXE version information corrected

## Security and release validation
- [ ] Independent security audit, govulncheck and longer fuzzing
- [ ] Microsoft Defender scan of a release build and notices review
- [ ] Update install and rollback on Windows (passed with real processes on Linux)

## Real network validation
- [ ] QUIC, WebRTC, HTTPS, swarm and helper between independent networks
- [ ] Benchmark 230 to 250 GB transfers and scans on capable hardware
- [ ] Trial loss repair, two adapters and Tailscale QUIC on real networks
- [ ] Delta between whole ZIP downloads of a shared folder

## Windows and browser validation
- [ ] Windows 10 and 11 at several DPI settings: startup, tray menu, sleep, window memory, extraction, queue
- [ ] Browser folder permissions, full disk, long paths, interrupted saves and unsupported browsers

## Product, still to add
- [ ] Starting addresses for public discovery in `directory-hosts.txt`. Without them, people add an address by hand
- [ ] Extending a link's expiry for people who are already seeding it
- [ ] CPU, memory and battery use measured on Windows

## Torrents, separate from the app
Stage 1 of 4 is done.

## Changed in v1.6.4-beta
### Highlights
- The whole app is rebuilt to match the new design: Home, Upload / Download, Networking and Settings
- Photo block list: when a Moderator removes a profile photo, the same picture is refused everywhere, with a new Moderator panel (reports, reported people, hide photo, mute)
- Role codes now have a Redeem button on the name screen and in About, with green "Code redeemed." and red errors showing tries left
- Start with Windows switch in Settings, and a gold person picture as the default profile photo
- Terms of Service version 1.6

### Everything else
- Networking contributions list shows 5 links at a time with scrolling
- "More settings" popup holds the extra options; "?" help buttons explain the switches
- The M logo on the startup screen sits in the middle of the bridge
- The Set your name step still follows the Terms

### Bug fixes and patches
- Fixed: the "Update available" notes popup now fits inside the window
- Fixed: an automatic update was rolled back with "did not start correctly" because the new build reported its version with "-beta" while the updater expected the plain release tag; it now reports the tag, so updates stay installed
- Fixed: the speed check reported 0 download on PCs with a coarse clock, which also failed the GitHub test run
- Patch: role codes allow 5 wrong tries per round, then lock for 10 minutes, 30 minutes, 1 hour, 6 hours, 1 day, 3 days and up to 10 days; the lock survives restarts

### Still to do
- Torrent support is still pending development
- Account recovery by email
- Chat limits dialog

### How to install
1. Upload `MagisBridge v1.6.4-beta (Source).zip` to the Magis-Bridge-Main repo; the build unpacks it, builds the EXE and publishes the release
2. Open the release, download the Bridge ZIP and run the EXE; people on an older build see the gold "Update available" button

### First start
1. Accept the Terms (version 1.6 asks everyone again), then pick a name; add a role code in the same step if you have one
2. Turn Chat on in Settings; the first message runs the one-time computing check

## Changed in v1.6.2-beta
### Highlights
- Chat (off by default): Global, link and private rooms with Moderator tools; the first message needs a one-time computing check on your PC
- Role codes in an "I have a code" dropdown on the name screen; three wrong codes lock entry and offer help on GitHub
- Global chat follows the delay the owner sets, up to 60 minutes, and a change is pinned in red at the top of chat for 15 seconds
- Terms of Service version 1.5 and an animated bridge splash startup

### Everything else
- System notices from the owner are pinned at the top of chat in a full red border
- Chat is checked less often when it is quiet or the window is hidden, which saves network
- Names are up to 16 characters; only names containing "Magis" are refused

### Bug fixes and patches
- Fixed: the one-time computing check could hang on some PCs
- Patch: three wrong codes lock code entry for 5 minutes, then longer

### Still to do
- Torrent support is still pending development
- Perceptual-hash photo blocklist
- Account recovery by email

### How to install
1. Upload `MagisBridge v1.6.2-beta (Source).zip` to the Magis-Bridge-Main repo; the build unpacks it, builds the EXE and publishes the release
2. Open the release, download the Bridge ZIP and run the EXE; people on an older build see the gold "Update available" button

### First start
1. Accept the Terms (version 1.5 asks everyone again), then pick a name; open "I have a code" if you have a role code
2. Turn Chat on in Settings; the first message runs the one-time computing check

## Changed in v1.6.0-beta
### Highlights
- Role codes: a Role code row in Settings and an optional code next to every name field (an owner code unlocks the Magis name); redeeming reports the name and user ID to the hub so the Vault fills them in by itself
- The owner identity key is built in as Owner
- Chat (off by default): Global, link and private rooms, signed messages kept in memory only, one message per 5 seconds per room
- Moderator role: delete messages, mute or ban for 30 days, hide photos; only someone of higher rank can act on you
- Customize profile: photo checked on this PC for explicit content, and a short description
- New startup: animated bridge splash with a 15-second loading line, reworded Terms (version 1.3) with Skip for now
- Help ? cards on settings that need explaining

### Everything else
- Names are up to 16 characters; only names containing "Magis" are refused ("Invalid name, please choose another.")
- Reports by reason go to moderators; hate speech is blocked in chat, swearing is starred by Hide profanity
- Role list numbers: 3 is now Moderator, custom roles start at 4 (re-sign the list from the new vault)
- Third-party notices for NSFWJS (MIT) and TensorFlow.js (Apache 2.0)

### Still to do
- Account recovery by email (designed, switched off)
- Perceptual-hash photo blocklist, report counts per reason in a moderator panel, chat limit settings dialog
- Port of the remaining mockup screens (Home layout, Networking graph, side-by-side discovery)

## Changed in v1.5.2-beta
### Highlights
- New gold and graphite look with the gold M logo
- Update button: shows what is new, installs on click and restarts
- Tailscale reconnects by itself, and file sharing is greyed out until it is connected
- Be a helper is always on, so downloading and seeding work without Tailscale
- GitHub build: upload a source ZIP and it unpacks, builds and publishes a release

### Everything else
- New gold and graphite look on every tab (same layout and tab order).
- New gold M logo in a rounded border in the window, the EXE and the tray, drawn at high resolution (icon sizes 16 to 256, window logo 512 px) so it stays sharp on any screen.
- The bridge picture background was removed: smaller app, less to draw.
- GitHub build (Bridge.yml): upload a source ZIP and it unpacks into the main folder (README and all), removes the older source files and older ZIPs, builds, tests, and publishes a new release for every build with this change log.
- The version label is now beta instead of preview (menu, footer and file names). Releases are tagged with the plain number, like v1.5.2, so the app's update check finds them.
- Docs reorganised: README.md (formatted for GitHub, rewritten) is at the top and the guides are in the docs folder; HANDOFF.md and the legacy notes are no longer part of the source. Only the README and docs are unpacked into the repository; the source stays in the ZIP.
- Updates: the app checks GitHub every time it opens. When a newer release exists, an Update available button appears; hovering shows what is new, and clicking downloads it with a progress box and restarts into the new version (waits if a transfer is running). Nothing installs unless the person clicks. Needs the update key set up once.

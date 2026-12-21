
## Native BitTorrent engine — approved extension

The user explicitly requires an original Magis Bridge torrent engine in Go. qBittorrent is a behavioral, usability and interoperability reference only. Do not copy or embed qBittorrent source, libtorrent, or another existing torrent engine (including the previously suggested anacrolix/torrent). General-purpose networking, cryptography and storage libraries remain acceptable. Implement against published BitTorrent protocol specifications. Keep the single Windows EXE, original artwork, GitHub Actions and signed GitHub Releases updater. All earlier requirements remain in force.

### Protocol and feature checklist
- Magnet URI parsing, metadata retrieval, .torrent import/create/export, magnet export; v1, v2 and hybrid torrents (BEP 3, 9, 52).
- HTTP/HTTPS and UDP trackers, DHT, peer exchange, TCP and µTP; WebTorrent interoperability as a separate tested transport extension.
- Public and private torrents; honor private tracker rules, disable DHT/PEX/local discovery and unauthorized cross-network sharing for private torrents as applicable.
- File selection, priorities, optional sequential downloading, rarest-first scheduling, endgame, pause/resume, force recheck, existing file verification, persistent progress and seeding, ratio limits and upload/download limits.
- NAT traversal and optional automatic port mapping (UPnP/NAT-PMP where supported), IPv6, optional VPN/interface binding and fail-closed behavior when a bound interface disappears.
- Mandatory piece verification (v1 SHA-1 protocol hashes, v2 SHA-256 Merkle verification; retain Bridge SHA-256 checks), bounded metadata parsing, safe paths, disk space checks, corrupted piece retry, duplicate download prevention, authenticated Bridge metadata and shared resource limits.
- Test interoperability with qBittorrent, Transmission and Deluge; do not claim compatibility before validation. Public torrent peers may see participant IP addresses; protocol encryption is not anonymity.

### Unified Bridge and torrent transfers
- Standard torrent, Bridge-only and explicitly authorized hybrid sharing; Automatic/Bridge/Torrent selection in Downloads. No additional primary navigation tab.
- Integrate creation and publishing into Uploaded source files; manage torrent seeding in Seeding; retain history, graphs, performance profiles and settings. Distinguish external torrent peers from authenticated Bridge sources and counts.
- Design a unified scheduler/storage layer to coordinate native QUIC, WebRTC and standard BitTorrent peers for compatible content. Map torrent piece boundaries and hashes to Bridge manifests; verify before reuse, avoid duplicate requests and concurrent conflicting writes. Do not assume arbitrary torrents or archive formats are compatible. Standard torrent clients do not speak custom Bridge QUIC.
- No automatic publication of imported torrents into the Bridge public directory; never expose private Bridge chains to public torrent networks. Require explicit authorization for hybrid publishing. Preserve owner identity only for Bridge chains; imported torrents do not imply verified publisher ownership.
- Shared bandwidth, gaming protection, disk/CPU budgets, diagnostics and persistent state across engines. Report actual protocol throughput and unique verified progress separately.

### Windows mirror link and file association integration
- Register per-user magnet: and magisbridge: protocol handlers and .torrent file association, with original Magis M icon and application registration for Windows Open with/default apps.
- Clicking a torrent mirror magnet link in a browser should offer Magis Bridge or open it when selected as default; respect Windows/browser consent and default-app controls, never forcibly override another default.
- Opening .torrent files launches Magis Bridge; HTTP(S) links to .torrent files can be downloaded then opened via association. Ordinary HTTP download mirrors are distinct and would need separate download-manager support, not implied by torrent support.
- Launch application if closed; forward arguments securely to existing instance if running, restore from tray, navigate to Downloads, fetch metadata, show file selection, destination and storage requirements, then confirm download in-app. Support multiple links/files and deduplicate by infohash/compatible identity.
- Settings > General: Magnet links and Torrent files association controls; show actual registration/default status and offer Windows default-app selection. Preserve or repair registration after signed updates or portable EXE relocation. Safely quote executable paths and treat incoming URI/file arguments as untrusted data.

### Acceptance and implementation status
- Build protocol conformance tests, malformed metadata/fuzz tests, tracker/DHT tests, private torrent isolation tests, v1/v2/hybrid verification tests, resume and corruption tests, cross-protocol scheduler tests, Windows browser/file association tests and update/relocation tests.
- Suggested sequencing: standard v1 TCP/tracker/magnet foundation, DHT/PEX/µTP, v2/hybrid and creation, Windows associations and persistence, WebTorrent and unified Bridge scheduling, security and performance validation. This is a proposed sequence, not a shipped build.
- User conversation decisions: native torrents like qBittorrent; explicitly own source rather than qBittorrent or another torrent engine; click torrent mirror links and have Magis Bridge appear like qBittorrent. No source implementation or runtime validation has occurred in this handoff.

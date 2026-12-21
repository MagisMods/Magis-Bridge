# Magis Bridge · implementation checklist

The approved visual reference is Design/Magis_Bridge_Experimental.html. Its example values are simulated. The current source preview adapts that design to the available local APIs. Keep Bridging - Torrent greyed out and inert with the EXPERIMENTAL FEATURES header until separately approved. Keep the app local, with GitHub for official builds and updates.

## Current Windows preview

- Extract the Windows ZIP into a writable folder. Exit any running copy first. Keep your original files and test with disposable copies. The executable is unsigned and requires Edge WebView2.
- Closing the window hides it when tray registration succeeds. Active transfers continue. Click the icon to restore, or right-click for Open and Exit. Exit stops transfers. If registration fails, closing exits.
- In Uploaded source files, choose a path and select Estimate storage. The scan uses file sizes and up to 16 samples of 256 KiB each. It times out after 45 seconds. ZIP and TAR.ZST projections are estimates, especially for mixed files. Original files shows raw size. Native downloads check additional bytes against free space when Windows reports it. This excludes extraction space and concurrent disk use.
- Direct QUIC starts with larger receive windows and can prefetch a third block after 32 MiB received on an active QUIC path, with an extra 8 MiB payload buffer. The sender still permits four streams per connection. Existing retry, checksum and pacing protections remain. Benchmark on independent machines before tuning further.
- Tests used Go 1.27.4. The standard Linux test suite passed. TestQUICRate passed with a 60 Mbps simulated cap and no fallback. The adapter reported that it could not adjust the socket receive buffer. This does not establish WAN throughput. Chromium against the local Linux backend verified projections, history and saving the destination. Windows tray, Windows disk checks and live GitHub access need verification.

## GitHub release configuration

The enclosed EXE has no official repository configured. It makes no update request in this state. On the official GitHub repo set the Actions repository variable MAGIS_RELEASE_REPO to the trusted owner/repository. The workflow embeds it during compilation. Use a stable vX.Y.Z tag for release builds and publish a GitHub Release with the Windows package. The workflow uploads an Actions artifact only. For preview builds the comparison version is v1.1.0-preview. A configured build checks public stable releases on opening and every six hours while running. Settings includes a manual check with a 15-minute server cache. View release opens the configured GitHub tag page. The client does not download or execute binaries. Signed unattended installation, rollback and authenticated private releases remain open. Do not place tokens in the binary.

## First steps for the next developer

- [ ] Extract the source ZIP to the repository root including .github. Run the included Windows workflow. Confirm Go 1.27.4 and dependencies resolve, run go test ./... and build the EXE. Go 1.27.4 resolved and cross-compiled the new unsigned Windows x64 EXE. Windows execution remains untested.
- [ ] Test on Windows with disposable files and two machines. Verify the window at 100%, 125% and 150% scaling, native pickers, source checks, all four formats, link copying, stop and restart, simultaneous receivers, resume, deletion prompts and failed operations. Check browser and desktop downloads separately.
- [ ] Test Start all with missing and changed sources, failure halfway through, reconnect and Stop all during recheck. Start all processes one restore at a time and stops on a reported error. Confirm the backend stops all live links, including any restore. Check the new default folder after restart and confirm history access stays local. Test installer and update preservation with backups.
- [ ] Check empty, long-name and high-count layouts. Finish matching the HTML reference including exact card density, graph alignment, dropdowns for supported options and accessible status messages. The locked section is a static reference with no working torrent service. Keep mock data out of active views.

## New source changes included

- ui.html integrates six views, live local counts, recent links, a rolling upload graph, share management, native download progress, in-app confirmation dialogs, history search and default folder controls. Unavailable discovery has a placeholder. The regular transfer handlers are retained. The session graph samples sender payload rate and does not measure wire traffic.
- main.go adds a pause-all action under the existing management checks and routes history and folder requests to panel.go. History shows up to the last 128 KiB of transferlog.txt. The default path is stored under the user configuration directory in MagisBridge/default-folder.txt. Clearing the field removes the preference value. Existing share records keep their original location.
- desktop_windows.go widens the launch bounds within the desktop work area. Shared receiver styling and receive.html remain unchanged.
- Browser checks used mocked HTTP responses in Chromium at 1280 × 720. Six tabs, three sample shares, cancelling Stop all, ZIP destination visibility, history and experimental locking were checked. Additional backend and QUIC checks are detailed above.

## Remaining regular features

- [ ] Test close-to-tray, Explorer restart, restore and exit on Windows. Add sleep prevention, optional minimize behavior, speed display and tray pause controls. Persist window geometry, settings, source trees, download queues, partial state, moved paths and versions across updates. Audit existing saved shares and resume before changing formats.
- [ ] Detect versions from metadata and manifests. Ask only when missing or conflicting. Add quick, incremental and deep verification with safe checkpoints and drive-aware scheduling. Benchmark 230 GB without weakening validation.
- [ ] Improve sample accuracy for mixed content. Add preparation times, temporary and extracted storage checks, safe verified extraction and optional archive retention. Add completion choices with separate confirmation for file deletion.
- [ ] Complete route-specific status, errorlog.txt and stalled download reporting, diagnostics, retry and fallback tests. Add download graphs, time ranges and network profiles. Audit existing QUIC, WebRTC, Tailscale and reuse paths before changing them.
- [ ] Add favorites, transfer priorities, per-user limits and official signed GitHub release verification, rollback and migration tests. The build workflow alone does not update the installed app.

## Deferred engineering and experimental work

- [ ] Benchmark direct QUIC without mandatory Tailscale, NAT traversal, fallback switching, adaptive streams, memory limits and resource scheduling. Throughput and scan times are goals only.
- [ ] Implement authenticated multi-source transfer, matching existing builds, verified partial seeding, persistent opt-in pools, scheduling and contribution accounting. Add searchable source serials and scale tests.
- [ ] Implement peer-hosted discovery, popular chains, owner-signed listings, reserved Magis identity, revocation, listing abuse protections and trustworthy counts. No central directory.
- [ ] Keep native torrent support deferred. See the original handoff archive for magnet and .torrent associations, peer interoperability, public and private tracker rules, safe import, publishing and pooling.
- [ ] Run corruption, access control, interrupted transfer, disk exhaustion, restart, recovery, latency and load tests before release.

The original requirements archive is included in Design. Later visual choices and the experimental lock take precedence. Older README and implementation notes describe the baseline.

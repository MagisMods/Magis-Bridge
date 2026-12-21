# Magis Bridge — approved overlay design handoff

Status: approved design direction, not implemented or runtime-tested. Preserve the current build's exact background artwork, logo and existing dark translucent foreground styling. Placeholder backgrounds are acceptable only in mockups. Use a wider default window, with everyday controls visible without scrolling; only file lists should need scrolling. Minimal icons, subtle separators, compact controls, no redundant cards. Remember layout and expanded sections. All prompts and notifications in-app.

## Navigation
Horizontal tabs: Uploaded source files | Downloads | Seeding | History | Settings. No standalone Network tab; network configuration and diagnostics live in Settings > Network. Network graphs remain collapsible in upload/download/seeding views, collapsed by default.

## Uploaded source files
Source path, Choose folder / Choose file, verified source size and automatically detected version. Add existing source via original share link and matching local files. Four compact format buttons: Original files, ZIP, TAR.ZST, ZIP · No compression. Each displays projected transfer size based on representative compression sampling during source scan. TAR.ZST profile Fast/Balanced/Maximum updates estimate. Show one compact line for savings, additional archive space and preparation time; remove separate storage details accordion. Archive destination only when relevant. Prepare share. Check free space automatically and warn/block when insufficient. Cache estimates; label projections and show actual size after preparation. Shared links list with status, upload speed, start/stop, copy link and details (secondary management actions including delete with confirmation).

## Downloads
Share link, destination, download action. Integrate download size, extracted size and peak required storage directly into menu, not a separate accordion. Keep archive after extraction checkbox default off; delete only after successful verification and only if not needed for seeding. Show final storage and free-space warning as appropriate. Active download rows show progress, bytes, speed, ETA, protocol, pause/resume, open folder, details (verify/remove with confirmation). Completion prompt offers persistent seeding, keep without seeding, remove record without deleting, or delete with separate confirmation.

## Seeding
Persistent local seeding pool, active source count, upload speed, total contribution; local shared file entries and verification/management actions, pause/resume all, add existing source. User controls participation and bandwidth, but shared optimizations cannot be disabled. Do not display a long remote seeder list or seeder dropdown.

## Network activity
Header: connection status (Native QUIC / Tailscale QUIC / WebRTC - Connected or Pending; Connection Failed), Bridge Downloaders count, Bridge Seeders count. Green/yellow/red status. Manual refresh after five failed automatic QUIC retries at 30-second intervals. Graph modes: Local activity, Swarm activity, Connection types, Individual user. No Top 5 or Top 25. Search source serial directly above graph; show only matching users while typing, select to inspect historical activity. No full remote source list or pagination. Optional comparison of explicitly selected sources may be retained only if it does not clutter the interface; latest mockup omitted that mode. Small swarms may show individual colored lines; large swarms aggregate with searchable individual activity. Time ranges 60s, 5m, 1h; adaptive scale and telemetry. All users named Source 00001 etc., persistent unique serial per swarm, never reused; local own label YOU - Source 00001 (actual assigned number). No public usernames/IP/computer names. Consistent colors. Distinguish unique progress from network traffic and complete seeders from partial contributors; counts may overlap and must not be misleading. Target 15,000+ users requires load testing; bounded connections and aggregated authenticated telemetry.

## History
Compact rows for completed transfers, shares, connection events and errors. Filter All / Completed / Errors. Details and log access.

## Settings (four categories)
General: Minimize to background (default on, closing window hides to Windows tray; explicit Exit), Prevent sleep during transfers. Remove Start with Windows. Tray: Open Magis Bridge, pause downloads, pause seeding, Exit; status and speeds.
Downloads: default folder, keep downloaded archives (default off), ask to seed completed downloads.
Performance: Automatic (default), Maximum throughput, Gaming optimized, Low resource; upload/download bandwidth limits. No toggles for automatic shared optimizations.
Network: connection status, refresh, protocol availability, expandable diagnostics, transferlog.txt and errorlog.txt access. No protocol/fallback disable toggles.
Always automatic/mandatory as appropriate: swarm acceleration, verified partial contributions, LAN acceleration, adaptive compression/scanning, workload balancing, fallback/recovery, integrity verification, signed manifests, backups, logging, session restoration, version detection. Preserve prior transfer engine requirements; this is a UI handoff, not a replacement for them.

## Implementation cautions
Use actual existing source assets and latest source ZIP when implementation begins. No source code was modified in this conversation. Mockup data (230 GB, 218.5 GB ZIP, 214.2 GB TAR.ZST, 15,000 peers, etc.) is illustrative only, not measured. Storage calculations must reflect actual archive/extraction strategy, temporary files and free space. Preserve user data and persistent records across updates. Test Windows DPI/resizing, tray lifecycle, accessibility, all navigation, confirmations, graph scaling and performance before shipping.

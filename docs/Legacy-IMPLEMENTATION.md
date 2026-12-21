# Magis Bridge 1.1.0 preview

Choose Connect to Tailscale beside the connection status. The embedded client opens your browser if sign-in or Funnel approval is required. A saved sign-in can reconnect automatically. You can still create a share directly. Only share links with people you trust.

A friend can use the browser without joining your network. For the new native features both parties should run this build. On the receiving PC, choose Downloads, paste the HTTPS share, select a fresh NTFS destination, then click Download. Shared folders arrive as a separate ZIP. A browser can still download original files. To resume, repeat with the same link and destination. Keep the partial file unchanged.

The optional reuse field points to the root of an existing matching installation. Keep the destination separate. Magis reads relative paths inside the selected folder, reconstructs candidate archive blocks using ZIP metadata and checks them against the sender's SHA-256 hashes. Missing or mismatched blocks are downloaded. Use only trusted links. Which blocks are requested may reveal matches to the sender. No games are installed, patched or launched.

Native transfers use up to three concurrent 8 MiB block requests, one outstanding disk write, adaptive Zstandard when it saves at least 5 percent, retries with raw bytes, and a full SHA-256 reread before publishing. Concurrent lookahead is skipped during local matching. The average counts verified payload bytes, excluding local reuse and protocol overhead. The automatic backoff uses response and write delays and cannot guarantee ping or bandwidth.

## Direct transfers

The sender still signs in and uses Funnel for the HTTPS share link, metadata, initial connection exchange, and fallback. The recipient does not need Tailscale. Use only private links from people you trust. Direct connections exchange network addresses with the peer, and use Cloudflare STUN to discover reachable addresses. There is no TURN service. Keep the sender running and the link available.

Use this build on both PCs for native QUIC. The EXE attempts an encrypted QUIC connection over ICE and UDP. It authenticates the temporary certificate against information obtained through the HTTPS share link. With managed downloads in desktop Chrome or Edge, the browser attempts a WebRTC data channel instead. Standard browser downloads use HTTPS. If native QUIC fails, Magis tries WebRTC, then the HTTPS link if needed. A shared Tailscale network can also carry native HTTPS traffic.

The receiving app shows the current route and latest block encoding. The sender shows the last block by share. Original means no additional transfer compression. Zstandard means lossless native block compression. The switch count includes changes in either encoding or route. Different users on the same link can cause it to change. Brief highlights draw attention to changes. Direct blocks are checked using the same hashes as HTTPS blocks.

## Limits and testing

The routing order favors direct delivery. There is no continuous fastest-route benchmark. Backoff responds to slow writes and response timing, without game detection or game latency tracking. No 30 MB/s guarantee. Matching blocks can reduce the amount of data needed. Reusing a folder never updates it in place.

Local tests covered native QUIC over loopback with an injected loopback network interface, actual Chromium WebRTC with loopback enabled, HTTP fallback, compressed and raw blocks, retry after corruption, and integrity checks. No live WAN, cross-router NAT, Windows execution or live Funnel verification. Test a small copy before relying on the preview.

Windows startup targets 1184 by 716 logical pixels, approximately 1480 by 895 at 125 percent scaling, centered on the cursor monitor and constrained to its work area. Test on your displays. The EXE is unsigned. Live Tailscale and Windows runtime remain unverified. Keep your originals.

ROUTE RECOVERY AND DIAGNOSTICS
Install this version on both PCs. Native downloads try QUIC first on compatible
links. When QUIC fails, the receiver tries WebRTC, then the original link.
During fallback, five QUIC retries run at 30-second intervals while the
download is active. Refresh QUIC on the left of the route line requests
one extra attempt. The browser uses WebRTC and HTTPS only. Unfinished
blocks still require a matching SHA-256 before they can be saved.
Bridge Downloaders counts active receiver sessions across your shares.
It excludes verification and cannot distinguish people using multiple tabs.

Both apps write transferlog.txt beside the EXE. For slow transfers, collect
the same two minutes from both PCs. Keep original logs private. Redact
filenames before sharing. The browser has no separate EXE log.

SOURCE shows average source read/check and compression times on the sender.
QUIC STATS shows round trip time, delay variation, congestion window and
cumulative transport counters. Look for increasing lost bytes together
with falling speed. Some lost packets may be reclassified later.
PERFORMANCE on the receiver summarizes completed blocks in roughly 15-second
windows, including time awaiting headers, receiving data, decoding, hashing,
disk writing and adaptive backoff. Parallel operations overlap. High header
time can include remote preparation and queueing. WebRTC queues reads on
one ordered channel. Useful payload excludes duplicate and local reuse.
STALL means 15 seconds without a verified block. A slow block can still
be arriving. RETRY includes the block and response status or error type.
VERIFY measures the final disk sync and SHA-256 reread separately.
Live internet performance and Windows runtime remain unverified.

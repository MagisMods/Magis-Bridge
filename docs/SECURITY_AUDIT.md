# Security review, v1.3.0-preview

A review of this source by Claude, the AI model that also wrote much of the recent code. It is not an independent or professional audit. Nothing was tested on Windows or against live networks.

## Fixed in this version
| Finding | Severity | Fix |
|---|---|---|
| Favorites saved share links in plain text, although share records are encrypted | Medium | Stored as one-way identifiers. Old entries convert on the next favorites change |
| Names from a share could use Windows device names, alternate streams or control characters | Medium | One strict name rule for shares, folder maps and archives (`safety.go`) |
| Any link holder could use all direct connection slots for every share | Medium | 48 per link out of 64 |
| `transferlog.txt` grew without limit | Low | Rotates at 8 MB, keeping one older file |
| Public share server kept idle connections open and accepted 1 MB headers | Low | 2 minute idle limit, 32 KB headers |
| Browser download page had no content security policy | Low | Plugins, base tag, forms and framing blocked |
| GitHub Actions used movable version tags | Medium | Pinned to exact commits |
| Peers could learn a link was removed only while connected (v1.2.0) | Medium | Removed links are remembered as hashes |

## Checked, no change needed
- Local control page: random path, exact host and origin checks, so other websites cannot drive the app
- Links and special files are refused when sharing. Folder reads cannot leave the chosen folder
- Pieces are checked before saving and before sending. Peer connections are pinned to one-time certificates
- Share names are inserted as text in both web pages
- Share, seed and queue records use Windows DPAPI

## New surfaces and their limits
- **Extraction:** new folder only, no links, no overwriting, no duplicate names, sizes and checksums enforced, removed on failure
- **HTTPS helper:** off by default. Only answers for swarms it belongs to. Addresses must be Tailscale sharing addresses, so a peer cannot aim other apps at another server
- **Updates:** Ed25519 signature, exact version match, no downgrades, checked again before install, rollback on failed start

## Added in v1.4.0-preview
- **Backup meeting points:** a helper cannot pause or remove someone else's share. Links with backups carry the file's SHA-256, and a finished download must match it. A dishonest helper could waste bandwidth, but not substitute a file
- **Rejoin records:** hold the link, so they use DPAPI. Deleted when a download completes or is cleared, and after 30 days
- **Source numbers:** tied to a secret per person and share. Returning people can be recognized by the sender of that share
- **Chunk lists:** made one file at a time on request, capped in number and size, only for people with the link
- **Tailscale QUIC:** only connects to Tailscale addresses

## Added in v1.5.0-preview
- **Passwords:** stretched with PBKDF2 (210,000 rounds) and stored only in that form, inside protected records. Requests carry a proof tied to one address, so another server cannot reuse it. Checked before anything else on the share link, helpers and backups. Eight wrong tries block an address for 30 seconds
- **Password limits:** a server that someone tricks you into using can try to guess a weak password from the proof. People who had the password keep their files. Changing it only stops new access
- **Expiry:** the sender stops at once. Honest apps stop seeding too, but a modified app could continue
- **Added files:** inherit the password and expiry of their link. Receivers can switch automatic additions off
- **Identities:** signatures cover the link and the file, so they cannot be moved. Anyone can choose any name. Only the code identifies a person. Reserved names are enforced once `MAGIS_OFFICIAL_KEYS` is set
- **Public discovery:** off by default, and each link needs separate consent. Only Tailscale sharing addresses are contacted. Listings are signed, expire within 7 days, cost a little computing to make, and are capped at 40 per address and 4,000 in total. The link is checked against its listing before a download
- **Public discovery limits:** nobody reviews listings. A determined spammer with many addresses could fill the list. Hiding and blocking are local
- **Torrent engine:** not part of the app

## Tests
Hostile manifests, tracker calls, helper calls, signatures and archives were fuzzed for 90 seconds (about 197,000 inputs) without a crash or a file outside its folder. Run longer with `go test -run XXX -fuzz FuzzHostileInput -fuzztime 1h .`

## Remaining risks
- Anyone with a link can download the files and join its swarm. Set a password or expiry for anything sensitive
- Swarm members see each other's network addresses, and helpers reveal their Tailscale address
- Downloaded programs are not marked with the Windows "from the internet" flag, so SmartScreen may not warn about them. Files are never opened automatically
- A sender could see false upload speeds if several people cooperate. The effect is limited to download order
- Known-vulnerability scanning of dependencies was not possible here. Run `govulncheck ./...`
- The program is unsigned until SIGNING.md is followed

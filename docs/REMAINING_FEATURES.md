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

## Changed in v1.6.15-beta
### Highlights
- Fix: a shared folder is no longer listed publicly with ".zip" added to its name; the listing shows the folder's own name

### Everything else
- Every text box now has a right-click menu with Cut, Copy, Paste and Select all (also Copy for any selected text, such as chat messages), in the menu theme and always on screen
- Fix: [Name] in chat messages was shown as plain text; it now glows gold and opens the bridge profile page
- Chat: the [ bridge menu lists bridge names without a file ending (no .zip, .exe and so on)

### Bug fixes and patches
- Fix: public listings of folders showed a made-up ".zip" ending that did not match what the owner shared

### Still to do
- Torrent support is still pending development
- Account recovery by email
- Chat limits dialog

### How to install
1. Upload `MagisBridge v1.6.15-beta (Source).zip` to the Magis-Bridge-Main repo; the build unpacks it, builds the EXE and publishes the release
2. Open the release, download the Bridge ZIP and run the EXE; v1.6.6 and newer install it by themselves, older builds see the gold "Update available" button

## Changed in v1.6.14-beta
### Highlights
- Fix: typing [ in chat froze the app when no public listings were loaded; the bridge menu now loads the list once and never loops

### Everything else
- Nothing else changed in this build

### Bug fixes and patches
- Fix: the [ bridge menu kept asking for the public list again and again whenever it was empty (discovery off, nothing listed or no connection), which froze the window; it now asks once and stays quiet

### Still to do
- Torrent support is still pending development
- Account recovery by email
- Chat limits dialog

### How to install
1. Upload `MagisBridge v1.6.14-beta (Source).zip` to the Magis-Bridge-Main repo; the build unpacks it, builds the EXE and publishes the release
2. Open the release, download the Bridge ZIP and run the EXE; v1.6.6 and newer install it by themselves, older builds see the gold "Update available" button

## Changed in v1.6.13-beta
### Highlights
- A public listing now ends within about 30 minutes of its owner going offline, unless someone is seeding a complete, checked copy: those seeders send a signed "still seeding" card that keeps the listing visible
- New public listings now reach everyone with discovery on within about 15 seconds: apps ask the hub whether anything is new, and the hub answers "nothing new" with an empty reply, so it uses almost no PC or network resources
- Each person can list up to 10 links in public discovery (was 40); the hub relay keeps the same limit per person
- Chat: type [ and a menu of public bridges appears above it; arrow keys move, Enter or Tab fills in [Name]. Regular users see only their own listings; moderators and above see every public listing. Every listing also has its own code (B- plus 8 characters, shown on the bridge profile page) that works inside the brackets, and [Name] or [Code] shows in gold and opens that bridge profile page
- Listing owners can now open their own public listing at any time (Edit in the list, or Edit public listing in the Your Bridges menu) to change its name, category and description, or unlist it; the name must contain the file or folder name and names and descriptions go through a strict profanity filter

### Everything else
- Your Bridges: every live row has a live upload graph behind it with the speed and number of downloaders; opening a row shows a Hosting panel (your PC versus traffic passed between downloaders, sent total, people in swarm, seeding, peak)
- Your Bridges: the graph now spans the whole row and keeps its scale when you open a link instead of disappearing and returning; the Hosting panel has a ? explaining what the swarm share means
- Your Bridges: new User Download % button opens a window in the center of the screen listing each source number with progress and speed, live; the fastest uploader is shown in pink with a ? explaining how data is passed on from them; its ? tooltip now floats above everything in the menu theme and is never cut off; it is re-checked every 5 seconds and moves to someone else once they are clearly faster (25% or more, twice in a row) so it does not flicker
- Your Bridges: an open row now shows just three buttons (User Download %, Open link page, More); View files, Password and expiry and Delete link moved into the More menu
- The owner's app re-signs its listings every 10 minutes while online (a listing lasts 30 minutes, was 3 days)
- The hub relay stores the "still seeding" cards and drops them after 30 minutes

### Bug fixes and patches
- Fix: listings of owners who went offline stayed visible for up to 3 days

### Still to do
- Torrent support is still pending development
- Account recovery by email
- Chat limits dialog

### How to install
1. Upload `MagisBridge v1.6.13-beta (Source).zip` to the Magis-Bridge-Main repo; the build unpacks it, builds the EXE and publishes the release
2. Open the release, download the Bridge ZIP and run the EXE; v1.6.6 and newer install it by themselves, older builds see the gold "Update available" button

## Changed in v1.6.12-beta
### Highlights
- Role codes typed on the start-up name screen (or in Settings) are now recognised even when they were made after this build was released: the app asks the hub for the newest signed role list at that moment instead of waiting for the 10-minute check

### Everything else
- Nothing else changed in this build

### Bug fixes and patches
- Fix: the home "Paste link from clipboard" button now fills the link box, opens the link's preview and takes you to the next screen
- Fix: the average download speed read far lower than the graph (2.5 vs 50-60 Mbps) because it counted time spent waiting for a sender and showed only fully checked pieces; it now averages only the time bytes were arriving, is shown in Mbps like the graph, and the Home/Networking download tiles show the network speed
- Fix: the small graphs behind the speed numbers spun when a download started; they no longer rotate
- Fix: pasting a link anywhere on the home page (even when the box is not selected) now puts the link straight into the box and opens its preview; a link pasted with extra words around it is cleaned to just the link
- Fix: public discovery showed nothing for other users, because a new app knew nobody to ask. It now always asks the hub too, and the hub keeps a relay of public listings (every app still checks the signatures itself)
- Fix: the vault now always shows the current name next to a redeemed code: a rename re-reports it, and the app re-reports every hour in case an earlier try could not reach the hub
- Fix: a valid code was rejected as "not valid" on a fresh start because the app had not received the latest role list yet; if the hub cannot be reached the app now says "Could not check this code right now. Connect to Tailscale and try again." and does not count it as a wrong try

### Still to do
- Torrent support is still pending development
- Account recovery by email
- Chat limits dialog

### How to install
1. Upload `MagisBridge v1.6.12-beta (Source).zip` to the Magis-Bridge-Main repo; the build unpacks it, builds the EXE and publishes the release
2. Open the release, download the Bridge ZIP and run the EXE; v1.6.6 and newer install it by themselves, older builds see the gold "Update available" button

## Changed in v1.6.11-beta
### Highlights
- "Use recommended speeds" now measures your real internet speed and fills all three limits: total upload and total download at about 80% of what was measured, and per downloader at half of the upload

### Everything else
- Nothing else changed in this build

### Bug fixes and patches
- Fix: the Networking "Links" tile counts the bridges you host right now and updates the moment one is added or deleted, instead of counting every link seen this session
- Fix: the boxes in the connection check (Internet download, Internet upload, Delay, Link to peers) have padding again, so numbers and letters no longer touch the edges
- Fix: the recommended speeds no longer come from the fastest speed seen this session, which showed 676 Mbps on a connection that is much slower

### Still to do
- Torrent support is still pending development
- Account recovery by email
- Chat limits dialog

### How to install
1. Upload `MagisBridge v1.6.11-beta (Source).zip` to the Magis-Bridge-Main repo; the build unpacks it, builds the EXE and publishes the release
2. Open the release, download the Bridge ZIP and run the EXE; v1.6.6 and newer install it by themselves, older builds see the gold "Update available" button

## Changed in v1.6.10-beta
### Highlights
- Every folder chooser (upload, download destination, default download folder, seeding folder, override folder) now opens the same Magis folder menu instead of the Windows dialog; Desktop, Downloads, Documents, Music, Pictures, Videos and AppData are listed first in your home folder and folders starting with a dot are hidden; pasted paths (with quotes, %APPDATA%, ~, forward slashes or a file path) now open correctly; joining asks you to confirm with a warning not to move the folder during a transfer
- The automatic unpack commit in GitHub now uses just the version as its title, for example v1.6.10-beta, with [skip ci] kept on a second line

### Everything else
- The web download page now offers only the original files in their live structure: the ZIP archive, TAR.ZST archive and One combined file buttons are removed and a browser cannot fetch the ZIP; the Save location box is gone; the rest of the page layout is unchanged and the app itself is not affected
- Share & Formatting: the Original files, ZIP, TAR.ZST and ZIP no compression buttons are removed; links always share the original files
- Clicking Download on the web page hands the files straight to your browser, which saves them to your Downloads folder (or wherever the browser is set to ask), so the folder picker and its Downloads error are gone
- New Settings switch "Install updates automatically", off by default; with it off the app still checks every minute and shows the Update available button, and you install it yourself
- Videos and audio can be played inside the folder menu before you choose them (mp4, webm, mov, mkv, mp3, wav and more); the menu keeps one fixed size so the buttons never move
- The folder menu can now show files too: choosing what to share lists every file type (including .exe), previews pictures and the start of text files, and shows the type and size for everything else; the Upload Browse button and the file choosers use it
- About: the copyright line now sits alone at the bottom of the box, and the buttons run Check for updates, View terms, Transfer history, More settings

### Bug fixes and patches
- Nothing in this build

### Still to do
- Torrent support is still pending development
- Account recovery by email
- Chat limits dialog

### How to install
1. Upload `MagisBridge v1.6.10-beta (Source).zip` to the Magis-Bridge-Main repo; the build unpacks it, builds the EXE and publishes the release
2. Open the release, download the Bridge ZIP and run the EXE; v1.6.6 and newer install it by themselves, older builds see the gold "Update available" button

## Changed in v1.6.8-beta
### Highlights
- System messages in chat show their small red lightning icon again instead of a huge circle

### Everything else
- Nothing else changed in this build

### Bug fixes and patches
- Fix: the System icon in the pinned notice and in chat messages is locked to its normal size

### Still to do
- Torrent support is still pending development
- Account recovery by email
- Chat limits dialog

### How to install
1. Upload `MagisBridge v1.6.8-beta (Source).zip` to the Magis-Bridge-Main repo; the build unpacks it, builds the EXE and publishes the release
2. Open the release, download the Bridge ZIP and run the EXE; v1.6.6 and newer install it by themselves, older builds see the gold "Update available" button

## Changed in v1.6.7-beta
### Highlights
- Chat updates arrive faster while the window is open (every 4 seconds, 10 when quiet), so a chat clear shows up almost at once, with a fading "Chat was cleared for everyone" line
- Joining a bridge now opens a folder picker with a warning not to move the folder during a transfer; if a paused download's folder was moved, Bridge notices and asks for the new location
- A paused share whose files changed keeps the same link and moves to the current files automatically
- Updates feel like a page refresh: the new version opens straight away in the same window position and shows "Updated to vX"
- Terms are not asked for again after an update; they only return if the Terms version changes

### Everything else
- Terms of Service: the "(the Terms). If you do not agree, do not use the App." sentence is removed (Terms version stays 1.6)

### Bug fixes and patches
- Fix: resuming a paused share after an update no longer rechecks the whole folder just because a program touched a folder date; only file sizes and dates matter
- Fix: pressing play now ends with a clear message, either live and shareable, or what to do next, instead of leaving "Checking..." on screen
- Patch: the window position is saved just before an update restarts the app

### Still to do
- Torrent support is still pending development
- Account recovery by email
- Chat limits dialog

### How to install
1. Upload `MagisBridge v1.6.7-beta (Source).zip` to the Magis-Bridge-Main repo; the build unpacks it, builds the EXE and publishes the release
2. Open the release, download the Bridge ZIP and run the EXE; people on an older build see the gold "Update available" button, and v1.6.6 installs it by itself

## Changed in v1.6.6-beta
### Highlights
- Updates are checked every minute and installed automatically in the background, with no manual restart, as soon as no transfer is running (unless Manual updates is on)
- Moderator panel rebuilt: summary tiles, one card per report, Dismiss and Dismiss all
- Reported links and torrents now have their own section in the Moderator panel

### Everything else
- Release checks use an ETag, so checking every minute stays within GitHub's limits

### Bug fixes and patches
- Patch: a failed or held release is never re-installed by the automatic updater

### Still to do
- Torrent support is still pending development
- Account recovery by email
- Chat limits dialog

### How to install
1. Upload `MagisBridge v1.6.6-beta (Source).zip` to the Magis-Bridge-Main repo; the build unpacks it, builds the EXE and publishes the release
2. Open the release, download the Bridge ZIP and run the EXE; people on v1.6.5 or older see the gold "Update available" button

## Changed in v1.6.5-beta
### Highlights
- The whole app is rebuilt to match the new design: Home, Upload / Download, Networking and Settings
- Join as seeder: on a listing, pick the folder that holds your copy. Bridge finds the real location even if you picked a parent folder, matches files by name and size, checks every block against the original owner's fingerprint and answers "Verified: Your copy matches the original from <owner>"
- Profiles rebuilt: roles named on a chip with a hover card (Creator of Bridge, Moderator and so on), a big Message button, Trust beside Their bridges, a Report window opened from a flag beside the name, and the same report flag on listing profiles
- Joined Bridges tiles: each joined bridge shows Your contribution and Downloaded with a progress bar, the file being worked on and how much is done
- Photo block list: when a Moderator removes a profile photo, the same picture is refused everywhere, with a new Moderator panel

### Everything else
- Your shares has cleaner buttons: View files, Open link page and Password and expiry up front, the rest under More, and Delete on its own; More and the delete confirmation open as floating menus over the list, right under their buttons
- Starting a link shows "Verifying files" with a progress bar on its row, then it turns Live; Copy shows a short "Copied" badge
- Profile settings: Save profile and Preview sit under a taller description box, with the photo-visibility "?" and dropdown beside them. Save profile only appears when you change something
- Saved links from older builds are now upgraded automatically on start, and every future update can add its own step
- Start sharing and Recheck now show a "Verifying files" popup with the file being checked above a live load bar, its percentage and size, and a Cancel button
- Public discovery refreshes by itself every few seconds, so new listings that match what you typed appear without clearing the box, and its rows are cleaner
- Public discovery rows show only a Profile button. It opens the listing's own profile (name, details, description, Join bridge, Join as seeder, Hide); the owner's profile opens only by clicking their name
- Rooms column: Private and Links are plain labels, each private or link chat has a × to close it (it comes back when a new message arrives), and the collapsed column is a small centered button
- Browse Folders opens the in-app folder browser (drives, up, type a path, New folder, free space)
- Beta tag removed from Private swarm; the Help ? marks are centered in their circles and on their text lines across the menu; clicking outside a profile window closes it
- "Your shares" is now "Your Bridges". A new "Joined Bridges" box lists the bridges you join (this session) with a Chat button; joining a bridge switches to Upload / Download and scrolls to it
- The chat window can be dragged by its title bar (double-click the bar to put it back); "Only people I trust" now also shows people with a role (Trusted sender, Moderator, Developer, Owner), and profiles have Trust and Unblock buttons; profile windows redesigned (listing, person and moderator tools); Joined Bridges can be sorted
- Each discovery row has a copy icon next to Profile that copies the bridge link (works pasted into the app or opened as the https link)
- Cleaner listing and person profile windows. The listing window has one Join bridge button; its chat is listed automatically (also while chat is off) once you join or host a link
- Formatting (bold, italic, strikethrough, code, spoiler) with buttons above the profile description; chat messages stay plain text
- /w @name opens a private chat with that person; Private and Links labels show only when you have a chat there; each chat has a small close X
- Chat bar is compact when collapsed; menus open under their button and stay in front of dialogs
- Chat names use role colors, icon hover cards no longer run off the screen, the join box is gone, joined link and private chats are listed on the left under collapsible headings, and the whole room list can be collapsed
- Owner, developers and moderators skip the chat timer, message length limits, room shutdowns and the strict profanity setting, and lesser moderators cannot hide their messages
- First-start name card: ideas and Surprise me, a Skip button that picks a random name, Code (Optional) on its own line with Redeem centered beside the box, and Save and continue moved down
- Chat room list redesigned: Rooms header with a collapse button, Global, then Private and Links groups with short names and unread badges
- Start-up screens (Terms and name) fade and slide in with staggered steps and a soft glow on Save and continue; the loading screen is unchanged. The name card's Code (Optional) is now a drop-down
- Share or download box touched up: softer panel, taller aligned fields and buttons, gold focus glow, tidier labels
- Public discovery rows show a Profile button (Block person now lives in the profile window)
- Every button and menu row lights up slightly when you hover it, and each item in More has a ? help button
- Play all and Pause all now say what they are doing, or why nothing happened, in a message above the list
- Networking contributions list shows 5 links at a time with scrolling
- "More settings" popup holds the extra options; "?" help buttons explain the switches
- The M logo on the startup screen sits in the middle of the bridge
- The Set your name step still follows the Terms

- Every drop-down opens directly under its button and shows 5.5 rows before it scrolls; "?" cards show only on hover, above the icon, sized to their text and centered; positions are correct even when the window is zoomed out
- Public discovery filters tidied: search on its own row, category and sort below, and the "Only people I trust" chip moved beside the heading (it will drive torrent listings too)
- The chat window follows your cursor exactly when dragged, remembers where you put it and returns to that spot after collapsing; new chat messages stack from the bottom; copying a link shows "Copied to clipboard"
- Profile descriptions are capped at 150 characters including formatting symbols and can no longer overflow their box; report reasons are Malware, Hate or harassment, Spam or scam, Explicit photo and Other
- Role codes: the Redeem button on the name screen and in About, and a Start with Windows switch in Settings
- Terms of Service version 1.6

### Bug fixes and patches
- Preview and your own profile no longer need the network, and a profile seen once still opens when that person is offline
- Clicking your own name in chat opens your profile too
- Your Identifying Short Code now updates after you set or change your name
- Drop-down lists and "?" help cards now appear in front of pop-up windows such as List publicly
- Profile photo panel matches the height of the description box; Save profile, Preview and the dropdown are the same size and line up
- Upload photo text is centered like Remove photo
- Code redeem now sits below the About buttons
- Deleting a link that is being checked now says so instead of doing nothing
- Fixed a rare crash on closing a link while lost-packet repair was still waiting
- Fixed: the Delete confirmation in Your shares closed by itself within a second because the list redrew; it now stays until you choose
- Fixed: after a rolled-back update, Check for updates no longer keeps offering the same broken release; it says the release was rolled back and waits for the next one
- Fixed: the "Update available" notes popup now fits inside the window
- Fixed: an automatic update was rolled back with "did not start correctly" because the new build reported its version with "-beta" while the updater expected the plain release tag; it now reports the tag, so updates stay installed
- Fixed: the speed check reported 0 download on PCs with a coarse clock, which also failed the GitHub test run
- Patch: role codes allow 5 wrong tries per round, then lock for 10 minutes, 30 minutes, 1 hour, 6 hours, 1 day, 3 days and up to 10 days; the lock survives restarts

### Still to do
- Torrent support is still pending development
- Account recovery by email
- Chat limits dialog

### How to install
1. Upload `MagisBridge v1.6.5-beta (Source).zip` to the Magis-Bridge-Main repo; the build unpacks it, builds the EXE and publishes the release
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

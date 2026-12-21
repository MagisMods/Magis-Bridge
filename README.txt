MAGIS BRIDGE | v1.5.2-beta

Extract the Windows package to a writable folder. Run MagisBridge.exe.
Microsoft Edge WebView2 Runtime is required. Windows may warn that this
beta is unsigned. Verify the included SHA-256 before running.

Accept the terms and set your display name. Connect to Tailscale when
sharing. HTTPS/Funnel may require approval in your Tailscale account.
Share links privately. Anyone holding an active link may access its files.

Upload / Download lets you choose files, prepare a share and paste a
received link. Keep source files unchanged while sharing. An existing
matching folder can be reused read-only; use a separate destination.
Keep partial downloads for resumption. Verify received files before
removing originals.

Home shows quick actions and local activity. Networking shows transfer
graphs and route details. History searches local logs. Settings includes
profile, default folder and release checks. Bridging - Torrent and public
discovery are currently unavailable.

Closing to tray keeps the app running when tray registration succeeds.
Use the tray menu to reopen or exit. Live network behavior must be tested
on your own machines with disposable files.

Copyright © 2026 MagisMods. All rights reserved.
Third-party notices are in Notices.txt.

UPDATES
Magis Bridge checks https://github.com/MagisMods/Magis-Bridge for stable
releases. Releases signed with the official update key download in the
background and install the next time the app opens. Turn this off in Settings.
If a new version does not start, the previous one is restored. Builds without
an update key only offer the release page.

DOWNLOADS
Check link shows the size, version and space needed. Add to queue runs
downloads one after another. Extract after download unpacks ZIP and TAR.ZST
files into a new folder. Files are never opened automatically.

SHARES
Resuming a share checks file sizes and dates, and every piece is verified as
it is sent. A stopped share offers a full recheck, finding moved files, and
sharing the current files under the same link.

STARTUP AND BACKGROUND RECOVERY
Close older Magis Bridge processes in Task Manager once before testing this
startup fix. Launch the new EXE from an extracted, writable folder. Closing
the window hides it to the tray when registration succeeds. Launching the
EXE again should restore the existing window. If Windows blocks focus,
the taskbar button may flash. Right-click the tray icon to exit.
Startup diagnostics are in %LOCALAPPDATA%\MagisBridge\startup.log.
An unresponsive existing instance now produces a warning after 15 seconds.

SPEED LIMITS AND PRIVATE SWARM
Networking has upload, download and per-person limits in megabits per second.
Gaming mode slows transfers when your connection's delay rises.

Private swarm is a beta and is off by default. The sender and downloaders
must all turn it on and use v1.2.0 or later. People holding the same link then
trade verified pieces directly. They can see your network address, and your
upload is used. A download
can finish without the sender if connected people hold every piece. New people
can join without the sender through a link that includes backups.

Keep seeding finished downloads continues sharing completed files until you
turn it off, remove the entry or the sender removes the link. Seeding also
stops if the sender is unreachable for 72 hours. Do not move seeded files.

Be a helper serves people behind strict routers and keeps the swarm open while
the sender is offline. It uses your upload and Tailscale sharing, and swarm
members can see your Tailscale address. When helpers are available, Copy link
with backups makes a link that works without the sender. Browsers and versions
before v1.4.0 still need the sender.

UPDATING AN OLDER COPY
Choose the folder with your old copy under Choose a different game folder.
Changed files are compared by content and only the differences are downloaded.
The old copy is never modified.

SEVERAL DOWNLOADS
Add links to the queue and choose how many run at once, up to four. High
priority downloads get most of the bandwidth. Each one can be paused alone.

PASSWORDS, EXPIRY AND ADDED FILES
Set a password and expiry while creating a link, or later with Password and
expiry on a shared file. Send the password separately from the link. Versions
before v1.5.0 cannot open protected links, but browsers can.
Add files puts something new on a running link without restarting anyone.
Keep added files outside the original folder.

IDENTITY AND PUBLIC DISCOVERY
Settings can create an optional signed identity. Compare its code with the
person before trusting them, and make a backup. Losing it cannot be undone.
Public discovery on the Home page is off by default. It needs at least one
sharing address to start from, for example a friend who also turned it on.
Never list anything private.

BACKGROUND USE
A hidden window stops drawing and checking. Transfers continue at normal
speed. When nothing is moving, Windows is asked to use as little power as
possible.

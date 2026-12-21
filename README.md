# Magis Bridge

**Private file sharing for Windows.** Send big files and folders straight to friends over a link. Downloads resume, every piece is checked, and nothing goes through a company server.

> **Beta.** Test with files you can spare. Windows may warn that the app is from an unknown publisher until it is code signed.

## What it does

- **Share a file or folder** and get a private link. Anyone you give the link to can download it.
- **Downloads pick up where they left off.** Stop, close the app or lose the connection and carry on later.
- **Everything is verified** piece by piece, so a damaged or tampered download is caught.
- **Fast on a good connection.** It uses several connections at once and repairs lost data on its own.
- **Several people can help each other** (private swarm, optional), even when the sender is offline.
- **Lightweight.** It uses very little processor time in the background and keeps full speed when it is moving files.

## Get started

1. Download `MagisBridge-Windows-x64.zip` from the [latest release](../../releases/latest).
2. Unzip it into a folder you can write to, then run `MagisBridge.exe`.
3. If Windows asks, install the **Microsoft Edge WebView2 Runtime**.
4. Accept the terms and choose a display name.
5. Choose **Connect to Tailscale** when you want to share. Tailscale may ask you to approve HTTPS in your account.

Check the SHA-256 file that comes with the download before you run it.

## The six tabs

| Tab | Use it to |
| --- | --- |
| **Home** | Start quick actions, see shared links and current activity |
| **Upload / Download** | Share files, open a link, queue downloads, set a password and expiry |
| **Networking** | See live speed, set limits, turn on gaming mode and the private swarm |
| **Bridging - Torrent** | Experimental and switched off for now |
| **History** | Search past transfers and read the error log |
| **Settings** | Name, signed identity, default folder, background use and updates |

## Sharing and downloading

**To share:** open *Upload / Download*, choose a file or folder, and copy the link. Send it privately, because anyone holding an active link can download your files. Keep the shared files where they are while the link is active.

**To download:** paste a link. *Check link* shows the size, version and space needed before you start. You can queue up to four downloads at once and give each a priority. Finished ZIP and TAR.ZST files can be unpacked into a new folder. Files are never opened for you.

**Passwords and expiry:** set them when you make a link, or later with *Password and expiry*. Send the password separately. Versions before 1.5.0 cannot open protected links, but browsers can.

**Adding files later:** *Add files* puts something new on a running link without restarting anyone. Keep added files outside the original folder.

**Updating an older copy:** under *Choose a different game folder*, pick the folder with your old copy. Only the changed parts are downloaded and the old copy is never touched.

## Private swarm (beta, off by default)

People with the same link can trade verified pieces with each other, so a download can finish even if the sender goes offline. Everyone, including the sender, must turn it on and use v1.2.0 or later. Members can see each other's network address and your upload is used.

- **Keep seeding finished downloads** keeps sharing completed files until you turn it off or the sender removes the link. It stops after 72 hours if the sender cannot be reached. Do not move seeded files.
- **Be a helper** serves people behind strict routers and keeps the swarm open while the sender is away. Others can see your Tailscale address. With helpers available, *Copy link with backups* makes a link that works without the sender.
- **Speed limits** for upload, download and per person are in *Networking*. **Gaming mode** slows transfers when your connection's delay rises.

## Roadmap

**Still to come**

| Area | What is planned |
| --- | --- |
| Testing | Trials between two PCs on different real networks, a real 230-250 GB transfer, CPU, memory and battery checks on Windows, an independent security audit |
| Public discovery | Starting addresses so a new install can find others (needs people to turn it on) |
| Expiry | Extending a link's expiry does not yet reach people already seeding it |
| Release setup | Update key and optional code signing (see [SIGNING.md](docs/SIGNING.md)) |

**Torrent engine (separate from the app)**

1. Stage 1: the engine itself. Done.
2. Stage 2: magnet links, DHT and limits.
3. Stage 3: v2 and hybrid torrents, plus encryption.
4. Stage 4: joining the engine to the app.

The full checklist of what is added is in [REMAINING_FEATURES.md](docs/REMAINING_FEATURES.md).

## Updates

Magis Bridge checks [this repository](https://github.com/MagisMods/Magis-Bridge) for new releases. A release signed with the official key downloads in the background and installs the next time the app opens. If the new version fails to start, the old one comes back. You can turn this off in *Settings*. Builds without an update key only show the release page.

## Privacy and safety

- Share links privately. Direct and swarm downloads show your network address to the other side.
- *Public discovery* on the Home tab is off by default and only lists what people choose to publish. Never list anything private.
- An optional signed identity in *Settings* lets people recognise you. Compare its code with the person before trusting them, and keep a backup. A lost identity cannot be recovered.
- Closing the window keeps the app running in the system tray. Right-click the tray icon to open or exit.

## If something goes wrong

- **The window does not appear:** run the EXE again to bring back the existing window, or right-click the tray icon. If it still does not show, end old Magis Bridge processes in Task Manager once and start it again from an unzipped, writable folder.
- **Startup problems:** the log is in `%LOCALAPPDATA%\MagisBridge\startup.log`.
- **A link will not open:** use *Check link*, confirm the sender is online and the link has not expired.

## For developers

Upload a new source ZIP to this repository and the Bridge workflow unpacks it, builds it and publishes a release with a change log. The guides are in [`docs`](docs):

- [BUILD.md](docs/BUILD.md) builds, tests and the GitHub workflow
- [SIGNING.md](docs/SIGNING.md) update key, code signing and reserved names
- [SECURITY_AUDIT.md](docs/SECURITY_AUDIT.md) review notes
- [REMAINING_FEATURES.md](docs/REMAINING_FEATURES.md) what is added and what is still to do

---

Copyright © 2026 MagisMods. All rights reserved. Third-party notices are in `Notices.txt` inside the download.

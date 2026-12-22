# Magis Bridge

**Private file sharing for Windows.** Share a file or folder, send the link, and your friend downloads it straight from your PC. No company server holds your files.

> **Beta.** Test with files you can spare. Windows may warn about an unknown publisher until the app is code signed.

## Features

- **Private links** for files and folders, with optional password and expiry
- **Resumable, verified downloads** that survive closing the app or losing connection
- **Fast transfers** over several connections, with queue and priorities
- **Private swarm** (optional): people with the same link help each other, even when the sender is offline
- **Chat and profiles** (optional, off by default): Global, Reports, DMs and link rooms
- **Signed auto-updates** that roll back if the new version fails to start
- **Light on your PC**: very low use in the background

## Install

1. Download `MagisBridge-Windows-x64.zip` from the [latest release](../../releases/latest) and unzip it.
2. Run `MagisBridge.exe` (install the Edge WebView2 Runtime if Windows asks).
3. Accept the terms, pick a display name, and connect Tailscale to share.

## Use

- **Share:** *Upload / Download* → choose a file or folder → copy the link. Keep the files in place while the link is active.
- **Download:** paste a link, check it, and start. Only changed parts are fetched when updating an old copy.
- **Tabs:** Home, Upload / Download, Networking, Bridging - Torrent (experimental, off), History, Settings.

## Privacy

Send links privately; whoever holds an active link can download. Downloads show your network address to the other side. Chat and public discovery are off until you turn them on. Closing the window keeps the app in the system tray.

## Help

- **No window:** run the EXE again, or use the tray icon. Log: `%LOCALAPPDATA%\MagisBridge\startup.log`
- **Link won't open:** use *Check link*, and make sure the sender is online and the link hasn't expired.

## Developers

Upload a source ZIP and the workflow builds and releases it. See [`docs`](docs): [BUILD](docs/BUILD.md), [SIGNING](docs/SIGNING.md), [SECURITY_AUDIT](docs/SECURITY_AUDIT.md), [REMAINING_FEATURES](docs/REMAINING_FEATURES.md).

---

Copyright © 2026 MagisMods. All rights reserved. Third-party notices are in `Notices.txt`.

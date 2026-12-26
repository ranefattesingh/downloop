# Free Internet Download Manager (FIDM)

A download manager for Windows, macOS and Linux. It splits a file into parts, downloads them at the same time, and
picks up where it stopped after a pause, a dropped connection or a restart.

## Install

Download the file for your system from the repository's **Releases** page.

| System | File | Notes |
| --- | --- | --- |
| Windows 10 and 11 | `…-windows-amd64-setup.exe` | No administrator rights needed. `arm64` is for ARM PCs. `portable.exe` runs without installing. |
| macOS 12 or newer | `…-macos-universal.dmg` | Drag FIDM to Applications. Works on Apple and Intel chips. |
| Debian, Ubuntu 24.04 or newer | `…-linux-amd64.deb` | `sudo apt install ./fidm-….deb` |
| Fedora | `…-linux-amd64.rpm` | `sudo dnf install ./fidm-….rpm` |
| Other Linux | `…-linux-amd64.tar.gz` | Needs WebKitGTK 6.0. |

The installers are not signed with a paid certificate, so the first start shows a warning. On Windows choose
**More info > Run anyway**. On macOS open **System Settings > Privacy & Security** and choose **Open Anyway**.

Video downloads also need [yt-dlp](https://github.com/yt-dlp/yt-dlp), and ffmpeg to join picture and sound.

## What it does

| Area | Details |
| --- | --- |
| Transfer | HTTP, HTTPS, FTP and FTPS over up to 32 connections. When one finishes it takes half of the largest remaining part. |
| Recovery | Resumes after a crash or restart, retries with growing waits, and refuses to mix two versions of a file. An expired link can be replaced without losing progress. |
| Queues | Any number, each with its own order, downloads at once, schedule and action when finished (close, suspend, turn off, run a command). |
| Speed | One limit for everything and one per download, changeable while running. |
| Adding | Single links, lists, patterns such as `photo[001-120].jpg`, dropped or copied links, or every file linked from a site. |
| Video | Reads a page or stream and lets you pick the quality. |
| Files | Sorted into folders by type, checksum check, virus scanner command, and a look inside a ZIP before downloading it. |
| Access | Saved site logins (Basic), HTTP and SOCKS5 proxies. |

## Browser extension

1. In FIDM open **Settings > Browser** and copy the pairing code. The extension folder is shown there too.
2. Load the extension:
   - **Chrome, Edge, Brave, Chromium** (121 or newer): open `chrome://extensions`, turn on Developer mode, choose
     **Load unpacked** and pick the folder.
   - **Firefox** (128 or newer): open `about:debugging#/runtime/this-firefox`, choose **Load Temporary Add-on** and
     pick `manifest.json`. Firefox removes it when it closes, unless Mozilla has signed it (free, "unlisted", at
     addons.mozilla.org).
3. Paste the pairing code in the page that opens.

If FIDM is closed, the browser downloads as usual.

## Terminal

    fidm https://example.org/file.iso               # add to the running app
    fidm -get -x 16 -d ~/Downloads https://…        # download right here, no window
    fidm -hidden                                    # start in the tray

## Limits

- Copy-protected (DRM) video cannot be downloaded.
- Downloads that a site starts by submitting a form stay in the browser, because the request cannot be repeated.
- NTLM and Digest logins are not supported.
- A new speed limit reaches a running video download only after a pause and start.
- Schedules run only while FIDM is open or in the tray.
- Site logins and cookies are stored unencrypted in your account's settings folder.

## Development

The program is in [go/](go/) and needs only Go. [CLAUDE.md](CLAUDE.md) explains the layout and the commands. The
first version, a Python prototype for Linux, is in [sluice/](sluice/).

# Downloop

**The all-in-one download manager** for Windows, macOS and Linux: files, video, playlists, subtitles and torrents. It splits a file into parts, downloads them at the same time, and
picks up where it stopped after a pause, a dropped connection or a restart.

## Install

Download the file for your system from the repository's **Releases** page.

| System | File | Notes |
| --- | --- | --- |
| Windows 10 and 11 | `…-windows-amd64-setup.exe` | No administrator rights needed. `arm64` is for ARM PCs. `portable.exe` runs without installing. |
| macOS 12 or newer | `…-macos-universal.dmg` | Drag Downloop to Applications. Works on Apple and Intel chips. |
| Debian, Ubuntu 24.04 or newer | `…-linux-amd64.deb` | `sudo apt install ./downloop-….deb` |
| Fedora | `…-linux-amd64.rpm` | `sudo dnf install ./downloop-….rpm`. Not `rpm -i`: that does not fetch what it needs. |
| Other Linux | `…-linux-amd64.tar.gz` | Needs WebKitGTK 6.0. |

The installers are not signed with a paid certificate, so the first start shows a warning. On Windows choose
**More info > Run anyway**. On macOS open **System Settings > Privacy & Security** and choose **Open Anyway**.

Video downloads also need [yt-dlp](https://github.com/yt-dlp/yt-dlp), and ffmpeg to join picture and sound. Video sites
change often: when YouTube stops working, update yt-dlp first.

## Coming from Lanehaul

Version 1.0 was called Lanehaul. Quit it from its tray icon before you install Downloop. Your downloads, settings and
pairing code are taken over the first time Downloop starts. The `.deb`, `.rpm` and Windows setup remove Lanehaul; on
macOS delete it from Applications. Then load the browser extension again from the folder shown in **Settings > Browser**.

## What it does

| Area | Details |
| --- | --- |
| Transfer | HTTP, HTTPS, FTP and FTPS over up to 32 connections. When one finishes it takes half of the largest remaining part. |
| Recovery | Resumes after a crash or restart, retries with growing waits, and refuses to mix two versions of a file. An expired link can be replaced without losing progress. |
| Queues | Any number, each with its own order, downloads at once, schedule and action when finished (close, suspend, turn off, run a command). |
| Speed | One limit for everything and one per download, changeable while running. |
| Adding | Single links, lists, patterns such as `photo[001-120].jpg`, dropped links, or every file linked from a site. |
| Copied links | Copy the link of a file or video anywhere and Downloop offers to download it. Switch it off in **Settings > General**. |
| Video | Recognises YouTube, Vimeo, Dailymotion, Twitch and TikTok links, reads other pages and streams, and lets you pick the quality. When a page cannot be read, the browser extension offers the stream it was playing. |
| Playlists | Lists a whole YouTube playlist or channel, lets you choose videos and one quality (or sound only), and saves them numbered in their own folder. |
| Subtitles | For one video or a whole playlist: chosen languages, saved next to the video (SRT) or inside it (MKV, needs ffmpeg). Automatic captions are used when there is nothing better. |
| Torrents (new) | Magnet links and `.torrent` files, with a choice of files, pause and resume. Off by default: sharing after the download, up to a ratio you set. |
| Files | Sorted into folders by type, checksum check, virus scanner command, and a look inside a ZIP before downloading it. |
| Access | Saved site logins (Basic), HTTP and SOCKS5 proxies. |

## Browser extension

The extension is not in the browser stores; you load it by hand. One package works in every browser below. There is no
version for Safari.

1. In Downloop open **Settings > Browser** and copy the pairing code. The extension folder is shown there too. Or
   download `…-browser-extension.zip` from the **Releases** page and unpack it to a folder you will keep.
2. Load the extension:
   - **Chrome, Edge, Brave, Chromium** (121 or newer): open `chrome://extensions` (`edge://extensions` in Edge,
     `brave://extensions` in Brave), turn on **Developer mode**, choose **Load unpacked** and pick the folder. It stays
     installed as long as the folder stays where it is.
   - **Firefox** (128 or newer): open `about:debugging#/runtime/this-firefox`, choose **Load Temporary Add-on** and
     pick `manifest.json` in the folder. Firefox removes it when it closes, so load it again after each start.
3. Paste the pairing code in the page that opens and save.

After an update of Downloop, start it once and press the reload button of the extension on the extensions page. If you
use the zip, unpack the new one over the old folder first.

Downloads you start in the browser then go to Downloop. Videos get a small **Download video** button, with **Whole
playlist** next to it on YouTube playlists; the extension's popup can switch it off, everywhere or for one site.

If Downloop is closed, the browser downloads as usual.

## Terminal

    downloop https://example.org/file.iso               # add to the running app
    downloop -get -x 16 -d ~/Downloads https://…        # download right here, no window
    downloop -hidden                                    # start in the tray

## Limits

- While a torrent downloads, others who have it can see your internet address and get parts from you. Downloop asks
  your router to let them connect. With a proxy set by hand, torrents are refused, because they would go around it.
- Torrents have their own share of the speed limit: with one running, the total can be up to twice the limit.
- Clicking a magnet link in a browser opens Downloop on Linux only. Elsewhere copy the link or drop the `.torrent` file.
- Copy-protected (DRM) video cannot be downloaded, nor can private playlists and videos that need you to sign in.
- Only download video you have the right to keep. YouTube's terms restrict downloading.
- On Linux with Wayland, copied links are noticed at once when `wl-clipboard` is installed and the desktop allows it
  (KDE and Sway do). Elsewhere they are noticed when you switch to the Downloop window.
- Downloads that a site starts by submitting a form stay in the browser, because the request cannot be repeated.
- NTLM and Digest logins are not supported.
- A new speed limit reaches a running video download only after a pause and start.
- Schedules run only while Downloop is open or in the tray.
- Site logins and cookies are stored unencrypted in your account's settings folder.

## Development

Building needs only Go. [CLAUDE.md](CLAUDE.md) explains the layout and the commands.

## License

Copyright (C) 2026 Fattesingh Rane. Downloop is free software under the [GNU General Public License](LICENSE), version 3
or any later version, and comes without any warranty. The libraries inside it are listed in
[THIRD_PARTY.txt](THIRD_PARTY.txt).

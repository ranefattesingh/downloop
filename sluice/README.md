# Sluice

A download manager for Linux. It splits a file into parts, downloads them at the same time, and picks up
where it stopped after a pause, a dropped connection or a restart.

## Install

    ./install.sh

This installs for your user only and needs Python 3.11 or newer. If Qt (PySide6) is missing it is
downloaded into the app's own folder. To remove Sluice, run `./install.sh --uninstall`.

To run it without installing: `python3 -m sluice`

Video downloads also need `yt-dlp`, and `ffmpeg` to join video and sound.

## What it does

| Area | Details |
| --- | --- |
| Transfer | HTTP, HTTPS, FTP and FTPS. Up to 32 connections; when one finishes it takes over half of the largest remaining part. |
| Recovery | Resumes after a crash or restart, retries with growing waits, and refuses to mix two versions of a file. An expired link can be replaced without losing progress. |
| Queues | Any number, each with its own order, number of downloads at once, schedule and action when finished (close, suspend, turn off, run a command). |
| Speed | One limit for everything and one per download, both changeable while running. |
| Adding | Single links, lists, patterns such as `photo[001-120].jpg`, dropped or copied links, or every file linked from a site. |
| Video | Reads a page or stream and lets you pick the quality. |
| Files | Sorted into folders by type. Checksum check, virus scanner command, and a look inside a ZIP before downloading it. |
| Access | Saved site logins (Basic), HTTP and SOCKS5 proxies. |

## Browser extension

1. In Sluice open **Settings > Browser** and copy the pairing code. The extension folder is shown there too.
2. Load the extension:
   - **Chrome, Chromium, Edge, Brave** (121 or newer): open `chrome://extensions`, turn on Developer mode, choose
     **Load unpacked** and pick the folder.
   - **Firefox** (128 or newer): open `about:debugging#/runtime/this-firefox`, choose **Load Temporary Add-on** and
     pick `manifest.json`. Firefox drops it when it closes. To keep it, have Mozilla sign it (free, "unlisted", at
     addons.mozilla.org) or use Firefox Developer Edition or ESR with `xpinstall.signatures.required` off.
3. Paste the pairing code in the page that opens.

Downloads whose type is in one of your categories now go to Sluice. If Sluice is closed, the browser downloads as
usual. The extension's button lists audio and video seen on the page, and can leave chosen sites alone.

## Terminal

    sluice https://example.org/file.iso              # add to the running app
    sluice --get -x 16 -d ~/Downloads https://…      # download right here, no window
    sluice --hidden                                  # start in the tray, for autostart

## Limits

- Copy-protected (DRM) video cannot be downloaded.
- Downloads that a site starts by submitting a form stay in the browser, because the request cannot be repeated.
- NTLM and Digest logins are not supported.
- Schedules run only while Sluice is open or in the tray.
- Site logins and cookies are stored unencrypted in `~/.local/share/sluice`, readable only by your account.

## Development

    python3 -m unittest discover -t . -s tests    # engine, protocols and UI
    python3 -m tests.e2e_firefox                  # the real app with real Firefox

`sluice/engine` has no dependencies outside Python's standard library. `task.py` is the segmented download,
`manager.py` the queues, scheduler and storage, `net.py` the protocols. `sluice/ui` is the Qt window and
`sluice/server.py` the local, token-protected address the extension talks to.

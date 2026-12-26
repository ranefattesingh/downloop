# Downloop

A segmented download manager for Windows, macOS and Linux, written in Go with a Wails v3 window.
Licence: GPL-3.0-or-later; new dependencies must be compatible, then run `scripts/notices.sh`.

## Layout

- `internal/engine`: no user interface. `task.go` one segmented download, `manager.go` list, queues, scheduler and
  storage, `net.go` and `ftp.go` protocols, `media.go` yt-dlp, `subtitles.go` its subtitles, `torrent.go` torrents, `playlist.go` video links and playlists, `grabber.go` site files, `naming.go` file names.
- `internal/sys`: everything that differs per system. Put such code here, not behind `runtime.GOOS` checks elsewhere.
- `internal/api`: loopback address for the browser extension and a second `downloop` launch.
- `cmd/downloop`: the program. `app.go` holds the methods the page can call; `frontend/` is plain HTML, CSS and JS with no build step.
- `extension/`: browser extension, embedded in the program.
- `e2e/`: tests with real Firefox and with the real window in containers. `e2e/fake` stands in for yt-dlp, ffmpeg and the clipboard.

## Commands

    go test -race -tags "nosqlite purego_utp" ./internal/...  # engine, about 10 s; the tags leave out C code we do not ship
    CGO_ENABLED=0 go vet -tags "production purego" ./...
    scripts/build.sh linux amd64                      # also windows, darwin; result in dist/
    python3 e2e/ui.py shots                           # interface in Firefox, with pictures
    python3 e2e/extension.py                          # extension with the program
    python3 scripts/icons/draw.py                     # PNG icons from scripts/icons/icon.svg, needs Firefox
    e2e/native/run.sh shots                           # real window on Ubuntu and Fedora, needs Docker

## Rules that are easy to break

- Always build the program with `CGO_ENABLED=0` and the tags `production purego`, or use `scripts/build.sh`. It also
  sets the standard Linux loader path; without that a Nix-built Go makes a program that starts on no other computer.
- `Manager.mu` guards every `Download` field. A task changes its download only inside `m.update`. Never take
  `Manager.mu` while holding `task.mu`.
- Flush file data before saving progress (`checkpoint`), so a crash never claims bytes that are not there.
- Cookies and logins go only to the original link's host (`Request.Origin`), never to a redirect target.
- When the size is unknown, the end of the stream must close the segment, or it is downloaded again without end.
- Close a file before renaming it; Windows refuses otherwise.
- The page inserts outside text only as text (the `h` helper), never as HTML.
- `App.State` must not carry passwords or cookies.
- `extension/video.js` runs inside web pages: it may only send `media` and `add`, and only after a real (trusted) click.
- Every yt-dlp call for one video needs `onlyOne`, or a link into a playlist downloads all of it.
- A torrent writes into files that exist: `placeTorrent` must choose a free name, and `dropTorrent` may delete only the torrent's own files.
- Tests keep torrents off the public network with `swarmSetup`.
- Up to version 1.0 the program was called Lanehaul. `legacy.go`, `oldHeader`, `replaces` in `nfpm.yaml` and `windows.nsi` look after its users.
- Keep the design our own: no artwork, icons or wording from other download managers.

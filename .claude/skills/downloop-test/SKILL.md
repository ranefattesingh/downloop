---
name: downloop-test
description: Run Downloop's tests, all of them or the ones that match a change. Use when asked to test, check or verify Downloop, and before calling a change finished.
---

# Test Downloop

Parts that do not depend on each other can run at the same time.

| Changed | Run |
| --- | --- |
| `internal/` | `go test -race -tags "nosqlite purego_utp" ./internal/...` |
| `internal/sys`, `scripts/`, `packaging/` | Vet for each system, see below |
| `cmd/downloop` | `python3 e2e/ui.py shots`, then look at the pictures |
| `extension/`, `internal/api` | `python3 e2e/extension.py` |
| `main.go`, a Wails update | `e2e/native/run.sh shots` (needs Docker) |

    for os in linux windows darwin; do CGO_ENABLED=0 GOOS=$os go vet -tags "production purego" ./... ; done

One engine test: `go test -race -tags "nosqlite purego_utp" -run TestRefreshKeepsProgress ./internal/engine`.

- `TestVideo` is skipped without yt-dlp and ffmpeg. Say so when it was.
- The browser tests need Firefox or Chrome. `BROWSER=firefox`, `BROWSER=chrome` or a path to Chrome picks one; without it
  Firefox goes first. After changing `extension/`, run `extension.py` in both. They use a temporary profile and never touch the user's own.
- To save time, build once and share it:
  `CGO_ENABLED=0 go build -tags "production server" -o /tmp/downloop-server ./cmd/downloop`, then set `DOWNLOOP_SERVER_BIN`.
- A test that fails now and then is a fault to look into, not to run again until it passes.

Fix a bug by first adding a test that shows it. The badly behaved server for that is in `internal/engine/site_test.go`.

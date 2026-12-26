---
name: lanehaul-package
description: Build Lanehaul programs or installers on this computer (.deb, .rpm, .tar.gz, Windows setup, Mac .dmg). Use when asked to build, package or make an installer without publishing.
---

# Build Lanehaul

Run in `go/`. Results go to `dist/`.

- Just the program: `scripts/build.sh linux|windows|darwin amd64|arm64 [version]`. Works for every system from any system.
- Installers: `scripts/package.sh linux|windows|darwin 1.2.3`

| Target | Needs |
| --- | --- |
| linux | Go only |
| windows | `makensis` (NSIS). Set `WEBVIEW` to Microsoft's WebView2 setup file to include it |
| darwin | A Mac. `MAC_SIGN_ID` picks a signing identity; without it the app is signed for local use only |

Without NSIS or a Mac, start the **Installers** workflow by hand on GitHub and download the files from the run.

Afterwards check the result: `dist/lanehaul-linux-amd64 -version`, or install the package in a container.

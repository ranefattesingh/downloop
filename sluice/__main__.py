"""`sluice [links]` opens the app, or hands links to the one already running."""
import argparse
import signal
import sys
import time
from pathlib import Path

from . import __version__


def extension_dir():
    here = Path(__file__).resolve().parent
    return next((p for p in (here / "extension", here.parent / "extension") if p.is_dir()), here)


def headless(urls, folder, connections):
    """Plain terminal download, without the app or its list."""
    import tempfile

    from .engine.manager import Manager
    with tempfile.TemporaryDirectory(prefix="sluice-") as home:
        m = Manager(home)
        code = 0
        try:
            for url in urls:
                dl = m.add(url, folder=str(Path(folder).resolve()), connections=connections)
                while dl.id in m.tasks:
                    task = m.tasks.get(dl.id)
                    if task and sys.stderr.isatty():
                        pct = f"{dl.received * 100 / dl.total:5.1f}%" if dl.total else f"{dl.received} B"
                        print(f"\r{pct}  {task.speed / 1e6:7.1f} MB/s  {dl.filename[:50]}\033[K", end="", file=sys.stderr)
                    time.sleep(0.2)
                if sys.stderr.isatty():
                    print("\r\033[K", end="", file=sys.stderr)
                if dl.status == "done":
                    print(dl.path)
                else:
                    print(f"{url}: {dl.error}", file=sys.stderr)
                    code = 1
        except (ValueError, KeyboardInterrupt) as e:
            print(str(e) or "Stopped", file=sys.stderr)
            code = 1
        finally:
            for i in list(m.items):
                if m.items[i].status != "done":
                    m.remove(i)
            m.close()
    return code


def main(argv=None):
    ap = argparse.ArgumentParser(prog="sluice", description="Segmented download manager.")
    ap.add_argument("urls", nargs="*", metavar="link")
    ap.add_argument("--get", action="store_true", help="download here in the terminal, without the window")
    ap.add_argument("-d", "--folder", default=".", help="folder for --get")
    ap.add_argument("-x", "--connections", type=int, default=8, help="connections for --get (1-32)")
    ap.add_argument("--hidden", action="store_true", help="start in the tray")
    ap.add_argument("--version", action="version", version=f"Sluice {__version__}")
    args = ap.parse_args(argv)
    if args.get:
        return headless(args.urls, args.folder, args.connections)

    import json
    import sqlite3

    from .engine.manager import DEFAULTS, Manager, data_dir
    from .server import ApiServer, call, load_token
    home, port = data_dir(), DEFAULTS["port"]
    if (home / "sluice.db").exists():
        try:
            row = sqlite3.connect(home / "sluice.db").execute("SELECT value FROM kv WHERE key='settings'").fetchone()
            port = json.loads(row[0]).get("port", port) if row else port
        except sqlite3.Error:
            pass
    if call(home, port, "ping"):
        for url in args.urls:
            call(home, port, "add", {"url": url})
        if not args.urls:
            call(home, port, "show", {})
        return 0

    from PySide6.QtCore import QTimer
    from PySide6.QtWidgets import QApplication

    from .engine.net import normalize_url
    from .ui import theme
    from .ui.window import Bridge, Window
    app = QApplication(sys.argv[:1])
    app.setApplicationName("Sluice")
    app.setDesktopFileName("sluice")
    app.setQuitOnLastWindowClosed(False)
    app.setWindowIcon(theme.app_icon())
    bridge = Bridge()
    manager = Manager(home, bridge.event.emit)
    theme.apply(app, manager.settings["theme"])

    def handle(action, payload):
        if action == "ping":
            exts = " ".join(c["exts"] for c in manager.settings["categories"]).split()
            return {"exts": exts, "min_kb": manager.settings["capture_min_kb"]}
        if action in ("add", "media"):
            payload["url"] = normalize_url(str(payload["url"]))
        if action == "batch":
            payload["urls"] = [normalize_url(str(u)) for u in payload["urls"]][:5000]
        bridge.request.emit(action, payload)
        return {"ok": True}
    window = Window(manager, bridge, load_token(home), extension_dir())
    try:
        api = ApiServer(home, port, handle)
    except OSError:
        api = None
        window.statusBar().showMessage(f"Port {port} is in use, so the browser extension cannot connect. "
                                       "Change it in Settings, Browser.")
    signal.signal(signal.SIGINT, lambda *_: app.quit())
    signal.signal(signal.SIGTERM, lambda *_: app.quit())
    if not (args.hidden and window.tray):
        window.show()
    for url in args.urls:
        QTimer.singleShot(0, lambda u=url: window.add_link(u))
    code = app.exec()
    window.timer.stop()
    if window.tray:
        window.tray.hide()
    if api:
        api.close()
    manager.close()
    return code


if __name__ == "__main__":
    sys.exit(main())

"""Real Firefox with the extension, paired with the real program."""
import hashlib, json, shutil, subprocess, tempfile
from pathlib import Path
from urllib.parse import unquote
from common import App, Firefox, SHA, Site, stop, until

# Firefox bars automation from extension pages, so a copy of the options page fills in its own form
# and reports to the test site.
DRIVER = """
setTimeout(() => {
  $("token").value = TOKEN; $("port").value = PORT; $("save").click();
  setInterval(async () => {
    const media = Object.values(await api.storage.session.get(null)).flat().map((m) => m.url);
    fetch("SITE/report?" + encodeURIComponent($("state").textContent + " | " + media.join(" ")));
  }, 200);
}, 500);
"""
site = Site()
site.routes = {"/report": (b"", "text/plain"), "/song.mp3": (b"\0" * 400_000, "audio/mpeg"),
               "/": (b'<a id=z href="/photos.zip">zip</a><audio src="/song.mp3" preload=auto></audio>', "text/html")}
with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as tmp:
    app = ff = None
    try:
        kept = Path(tmp, "browser")
        kept.mkdir()
        app = App(tmp, askBrowser=False)
        ff = Firefox(tmp, **{"browser.download.folderList": 2, "browser.download.dir": str(kept)})
        ext = Path(tmp, "extension")
        shutil.copytree(app.home / "extension", ext)  # the copy the program unpacked
        with open(ext / "options.js", "a") as f:
            f.write(DRIVER.replace("TOKEN", json.dumps(app.token)).replace("PORT", str(app.api)).replace("SITE", site.url))
        ff("Addon:Install", {"path": str(ext), "temporary": True})

        def report():
            last = [p for p, _ in list(site.log) if p.startswith("/report?")][-1:]
            return unquote(last[0].split("?", 1)[1]) if last else ""
        until(lambda: report().startswith("Connected"), "pairing through the options page")
        print("paired:", report().split(" | ")[0])
        ff.go(site.url + "/")
        ff.js("document.cookie = 'who=me'; document.getElementById('z').click()")
        out = Path(tmp, "dl/Archives/photos.zip")
        until(out.exists, "the program downloads the caught link")
        assert hashlib.sha256(out.read_bytes()).hexdigest() == SHA
        assert any(h.get("Cookie") == "who=me" and "FIDM" not in h["User-Agent"] and h.get("Referer") == site.url + "/" and "Range" in h
                   for p, h in site.log if p == "/photos.zip"), "cookie, referrer and agent are passed"
        until(lambda: not list(kept.iterdir()), "the browser's own copy is gone")
        until(lambda: "song.mp3" in report(), "audio on the page is noticed")
        print("download caught and verified, browser copy removed, audio noticed")
        subprocess.run([app.exe, site.url + "/second.zip"], env=app.env, check=True, timeout=10)
        until(Path(tmp, "dl/Archives/second.zip").exists, "a second `fidm <link>` hands over its link")
        app.proc.terminate()
        assert app.proc.wait(20) == 0, "the program ends cleanly"
        ff.go(site.url + "/")
        ff.js("document.getElementById('z').click()")
        until(lambda: any(p.stat().st_size == 6_000_000 for p in kept.iterdir()), "the browser keeps downloads when the program is closed")
        print("second launch hands over; closed program leaves the browser alone\nPASS")
    finally:
        stop(ff and ff.proc, app and app.proc)

"""Real app + real Firefox + the extension. Run: python3 -m tests.e2e_firefox"""
import hashlib
import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from urllib.parse import unquote

from sluice.engine.manager import Manager
from sluice.server import call, load_token
from tests.site import SHA, Site

ROOT = Path(__file__).resolve().parent.parent
# Firefox bars automation from extension pages, so a copy of the options page drives itself: it fills in
# the real form, then reports to the test site.
DRIVER = """
setTimeout(() => {
  $("token").value = TOKEN; $("port").value = PORT; $("save").click();
  setInterval(async () => {
    const media = Object.values(await api.storage.session.get(null)).flat().map((m) => m.url);
    fetch("SITE/report?" + encodeURIComponent($("state").textContent + " | " + media.join(" ")));
  }, 200);
}, 500);
"""


def free_port():
    with socket.create_server(("127.0.0.1", 0)) as s:
        return s.getsockname()[1]


class Marionette:
    def __init__(self, port):
        for _ in range(150):
            try:
                self.s = socket.create_connection(("127.0.0.1", port), 30)
                break
            except OSError:
                time.sleep(0.2)
        self.n = 0
        self._read()
        self("WebDriver:NewSession", {})

    def _read(self):
        size = b""
        while (c := self.s.recv(1)) != b":":
            if not c:
                raise EOFError("Firefox closed")
            size += c
        data = b""
        while len(data) < int(size):
            data += self.s.recv(int(size) - len(data))
        return json.loads(data)

    def __call__(self, name, args):
        self.n += 1
        raw = json.dumps([0, self.n, name, args]).encode()
        self.s.sendall(str(len(raw)).encode() + b":" + raw)
        _, _, err, value = self._read()
        if err:
            raise RuntimeError(f"{name}: {err['message']}")
        return value

    def js(self, code):
        return self("WebDriver:ExecuteAsyncScript", {"script": code, "args": []})["value"]


def until(test, what, timeout=20):
    end = time.time() + timeout
    while time.time() < end:
        if value := test():
            return value
        time.sleep(0.1)
    raise SystemExit(f"FAILED: {what}")


def main():
    site, procs = Site(), []
    site.routes["/"] = (b'<h1>t</h1><a id=z href="/photos.zip">zip</a><audio id=a src="/song.mp3" preload=auto></audio>', "text/html")
    site.routes["/report"] = (b"", "text/plain")
    site.routes["/song.mp3"] = (b"\0" * 400_000, "audio/mpeg")
    with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as tmp:
        home, port, mport = Path(tmp, "home"), free_port(), free_port()
        m = Manager(home)
        m.apply_settings(port=port, folder=tmp + "/dl", ask_browser=False, proxy_mode="none", notify=False)
        m.close()
        prof = Path(tmp, "profile")
        prof.mkdir()
        Path(tmp, "browser").mkdir()
        prefs = {"marionette.port": mport, "browser.download.folderList": 2, "browser.download.dir": tmp + "/browser",
                 "datareporting.policy.dataSubmissionEnabled": False, "browser.shell.checkDefaultBrowser": False}
        (prof / "user.js").write_text("".join(f"user_pref({json.dumps(k)}, {json.dumps(v)});\n" for k, v in prefs.items()))
        env = {**os.environ, "SLUICE_HOME": str(home), "QT_QPA_PLATFORM": "offscreen"}
        try:
            procs.append(subprocess.Popen([sys.executable, "-m", "sluice"], cwd=ROOT, env=env))
            procs.append(subprocess.Popen(["firefox", "--headless", "--no-remote", "--marionette", "-profile", str(prof)],
                                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))
            until(lambda: call(home, port, "ping"), "app answers")
            print("app is up")
            ff = Marionette(mport)
            ext = Path(tmp, "extension")
            shutil.copytree(ROOT / "extension", ext)
            with open(ext / "options.js", "a") as f:
                f.write(DRIVER.replace("TOKEN", json.dumps(load_token(home))).replace("PORT", str(port)).replace("SITE", site.url))
            ff("Addon:Install", {"path": str(ext), "temporary": True})
            print("extension installed")
            def report():
                last = [p for p, _ in list(site.log) if p.startswith("/report?")][-1:]
                return unquote(last[0].split("?", 1)[1]) if last else ""
            until(lambda: report().startswith("Connected"), "pairing through the options page")
            state = report().split(" | ")[0]
            print("paired:", state)
            ff("WebDriver:Navigate", {"url": site.url + "/"})
            ff.js("document.cookie = 'who=me'; const d = arguments[0]; document.getElementById('z').click(); setTimeout(d, 300);")
            out = Path(tmp, "dl/Archives/photos.zip")
            until(out.exists, "the app downloads the caught link")
            assert hashlib.sha256(out.read_bytes()).hexdigest() == SHA
            assert any(h.get("Cookie") == "who=me" and "Sluice" not in h["User-Agent"] and h.get("Referer") == site.url + "/"
                       and "Range" in h for p, h in site.log if p == "/photos.zip"), "cookie, referrer and agent are passed"
            until(lambda: not list(Path(tmp, "browser").iterdir()), "the browser's own copy is gone")
            print("download caught, verified, browser copy removed")
            until(lambda: "song.mp3" in report(), "audio on the page is noticed")
            print("audio on the page was noticed")
            procs[0].terminate()
            assert procs[0].wait(20) == 0
            ff("WebDriver:Navigate", {"url": site.url + "/"})
            ff.js("const d = arguments[0]; document.getElementById('z').click(); setTimeout(d, 300);")
            until(lambda: any(p.stat().st_size == 6_000_000 for p in Path(tmp, "browser").iterdir()), "the browser keeps downloads when the app is closed")
            print("app closed: browser kept the download\nPASS")
        finally:
            for p in procs:
                if p.poll() is None:
                    p.terminate()
                    try:
                        p.wait(10)
                    except subprocess.TimeoutExpired:
                        p.kill()
            site.close()


if __name__ == "__main__":
    main()

"""Shared by the end-to-end tests: a small test site, control of Firefox and Chrome, and the app in server mode."""
import base64, fcntl, hashlib, http.server, json, os, random, shutil, socket, subprocess, tempfile, threading, time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
DATA = random.Random(7).randbytes(6_000_000)
SHA = hashlib.sha256(DATA).hexdigest()


def free_port():
    with socket.create_server(("127.0.0.1", 0)) as s:
        return s.getsockname()[1]


def until(test, what, timeout=20):
    end = time.time() + timeout
    while time.time() < end:
        if value := test():
            return value
        time.sleep(0.05)
    if os.environ.get("GITHUB_ACTIONS"):
        print(f"::error::Timed out: {what}", flush=True)
    raise SystemExit(f"FAILED: {what}")


class Site:
    """Every path is the same 6 MB file unless it is listed in `routes`."""

    def __init__(self):
        self.log, self.rate, self.routes, self.names = [], 0, {}, {}  # names: the file name the server gives
        site = self

        class H(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def do_GET(self):
                path = self.path.split("?")[0]
                site.log.append((self.path, dict(self.headers)))
                if path == "/missing":
                    return self.send_error(404)
                if path in site.routes:
                    body, kind = site.routes[path]
                    self.send_response(200)
                    self.send_header("Content-Type", kind)
                    self.send_header("Content-Length", str(len(body)))
                    self.end_headers()
                    return self.wfile.write(body)
                start, end, rng = 0, len(DATA), self.headers.get("Range")
                self.send_response(206 if rng else 200)
                if rng:
                    a, b = rng[6:].split("-")
                    start, end = int(a), int(b) + 1 if b else end
                    self.send_header("Content-Range", f"bytes {start}-{end - 1}/{len(DATA)}")
                self.send_header("Content-Type", "application/octet-stream")
                if path in site.names:
                    self.send_header("Content-Disposition", site.names[path])
                self.send_header("Content-Length", str(end - start))
                self.end_headers()
                try:
                    for i in range(start, end, 8192):
                        self.wfile.write(DATA[i:min(end, i + 8192)])
                        if site.rate:
                            time.sleep(8192 / site.rate)
                except OSError:
                    pass
        self.srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), H)
        self.srv.daemon_threads = True
        self.url = f"http://127.0.0.1:{self.srv.server_address[1]}"
        threading.Thread(target=self.srv.serve_forever, daemon=True).start()


class Firefox:
    def __init__(self, tmp, **prefs):
        port, prof = free_port(), Path(tmp, "profile")
        prof.mkdir()
        prefs = {"marionette.port": port, "datareporting.policy.dataSubmissionEnabled": False, "browser.shell.checkDefaultBrowser": False, **prefs}
        (prof / "user.js").write_text("".join(f"user_pref({json.dumps(k)}, {json.dumps(v)});\n" for k, v in prefs.items()))
        self.proc = subprocess.Popen(["firefox", "--headless", "--no-remote", "--marionette", "-profile", str(prof)],
                                     stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

        def connect():
            try:
                return socket.create_connection(("127.0.0.1", port), 30)
            except OSError:
                return None
        try:
            self.s, self.n = until(connect, "Firefox starts", 40), 0
            self._read()
            self("NewSession", {})
        except BaseException:
            stop(self.proc)
            raise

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
        raw = json.dumps([0, self.n, name if ":" in name else "WebDriver:" + name, args]).encode()
        self.s.sendall(str(len(raw)).encode() + b":" + raw)
        _, _, err, value = self._read()
        if err:
            raise RuntimeError(f"{name}: {err['message']}")
        return value

    def js(self, code, *args):
        return self("ExecuteScript", {"script": code, "args": list(args), "sandbox": None})["value"]

    def go(self, url):
        self("Navigate", {"url": url})

    def shot(self, path):
        Path(path).write_bytes(base64.b64decode(self("TakeScreenshot", {"full": False})["value"]))

    def size(self, width, height):
        self("SetWindowRect", {"width": width, "height": height + 85})  # 85 for the tabs and the address bar

    def mouse(self, button, x, y, hold=0):
        self("PerformActions", {"actions": [{"type": "pointer", "id": "mouse", "parameters": {"pointerType": "mouse"}, "actions": [
            {"type": "pointerMove", "x": x, "y": y, "duration": 0}, {"type": "pointerDown", "button": button},
            {"type": "pause", "duration": hold}, {"type": "pointerUp", "button": button}]}]})

    def escape(self):
        self("PerformActions", {"actions": [{"type": "key", "id": "keys", "actions": [
            {"type": "keyDown", "value": "\ue00c"}, {"type": "keyUp", "value": "\ue00c"}]}]})

    def install(self, folder):
        self("Addon:Install", {"path": str(folder), "temporary": True})


class Chrome:
    """Chrome or Chromium over its debugging pipe: the only way in that may still load an unpacked extension."""

    def __init__(self, tmp, exe, downloads=None, youtube=None):
        prof = Path(tmp, "profile")
        (prof / "Default").mkdir(parents=True)
        if downloads:
            (prof / "Default/Preferences").write_text(json.dumps({"download": {"default_directory": str(downloads), "prompt_for_download": False}}))
        self.youtube, self.n, self.answers, self.news = youtube, 0, {}, threading.Condition()
        self.closed, self.writing = False, threading.Lock()
        ends = [*os.pipe(), *os.pipe()]
        # Chrome reads from 3 and writes to 4. Move ours out of the way first.
        high = [fcntl.fcntl(fd, fcntl.F_DUPFD_CLOEXEC, 20) for fd in ends]
        for fd in ends:
            os.close(fd)
        theirs_in, self.out, self.into, theirs_out = high
        args = [exe, "--headless=new", "--remote-debugging-pipe", "--enable-unsafe-extension-debugging", f"--user-data-dir={prof}",
                "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-component-update", "about:blank"]
        self.proc = subprocess.Popen(["bash", "-c", f'exec "$@" 3<&{theirs_in} 4>&{theirs_out} {theirs_in}<&- {theirs_out}>&-', "chrome", *args],
                                     pass_fds=(theirs_in, theirs_out), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        os.close(theirs_in)
        os.close(theirs_out)
        threading.Thread(target=self._read, daemon=True).start()
        try:
            self.page = None
            page = next(t for t in self("Target.getTargets")["targetInfos"] if t["type"] == "page")
            self.page = self("Target.attachToTarget", {"targetId": page["targetId"], "flatten": True})["sessionId"]
            self("Page.enable")
            if youtube:
                self("Fetch.enable", {"patterns": [{"urlPattern": "https://www.youtube.com/*"}]})
        except BaseException:
            stop(self.proc)
            raise

    def _read(self):
        rest = b""
        while True:
            try:
                part = os.read(self.into, 1 << 16)
            except OSError:
                part = b""
            if not part:
                break
            *whole, rest = (rest + part).split(b"\0")
            for raw in whole:
                m = json.loads(raw)
                if m.get("method") == "Fetch.requestPaused":
                    self._stand_in(m["params"])
                elif "id" in m:
                    with self.news:
                        self.answers[m["id"]] = m
                        self.news.notify_all()
        with self.news:
            self.closed = True
            self.news.notify_all()

    def _stand_in(self, p):
        """Answers for YouTube from the test site. Chrome insists on HTTPS there, which the site does not speak."""
        path = p["request"]["url"].removeprefix("https://www.youtube.com").split("?")[0]
        body, kind = self.youtube.routes.get(path, (b"", "text/plain"))
        self._send("Fetch.fulfillRequest", {"requestId": p["requestId"], "responseCode": 200, "body": base64.b64encode(body).decode(),
                                            "responseHeaders": [{"name": "Content-Type", "value": kind}]})

    def _send(self, name, args):
        with self.writing:
            self.n += 1
            n, m = self.n, {"id": self.n, "method": name, "params": args}
            if self.page and not name.startswith(("Target.", "Extensions.")):
                m["sessionId"] = self.page
            raw = json.dumps(m).encode() + b"\0"
            while raw:
                raw = raw[os.write(self.out, raw):]
        return n

    def __call__(self, name, args={}):
        n = self._send(name, args)
        with self.news:
            if not self.news.wait_for(lambda: n in self.answers or self.closed, 40):
                raise TimeoutError(name)
            if n not in self.answers:
                raise EOFError("Chrome closed")
            m = self.answers.pop(n)
        if "error" in m:
            raise RuntimeError(f"{name}: {m['error']['message']}")
        return m["result"]

    def js(self, code, *args):
        out = self("Runtime.evaluate", {"expression": f"(function () {{ {code}\n }})(...{json.dumps(args)})", "returnByValue": True, "awaitPromise": True})
        if "exceptionDetails" in out:
            e = out["exceptionDetails"]
            raise RuntimeError(e.get("exception", {}).get("description") or e["text"])
        return out["result"].get("value")

    def go(self, url):
        self("Page.bringToFront")  # the extension opens a tab of its own
        self.js("window.leaving = true")
        if error := self("Page.navigate", {"url": url}).get("errorText"):
            raise RuntimeError(f"{url}: {error}")
        until(lambda: self.js("return !window.leaving && document.readyState === 'complete'"), f"{url} loads")

    def shot(self, path):
        Path(path).write_bytes(base64.b64decode(self("Page.captureScreenshot", {"format": "png"})["data"]))

    def size(self, width, height):
        self("Emulation.setDeviceMetricsOverride", {"width": width, "height": height, "deviceScaleFactor": 1, "mobile": False})

    def mouse(self, button, x, y, hold=0):
        at = {"x": x, "y": y}
        self("Input.dispatchMouseEvent", {"type": "mouseMoved", **at})
        press = {**at, "button": ("left", "middle", "right")[button], "clickCount": 1}
        self("Input.dispatchMouseEvent", {"type": "mousePressed", **press})
        time.sleep(hold / 1000)
        self("Input.dispatchMouseEvent", {"type": "mouseReleased", **press})

    def escape(self):
        for kind in ("keyDown", "keyUp"):
            self("Input.dispatchKeyEvent", {"type": kind, "key": "Escape", "code": "Escape", "windowsVirtualKeyCode": 27})

    def install(self, folder):
        self("Extensions.loadUnpacked", {"path": str(folder)})


def browser(tmp, downloads=None, youtube=None):
    """Opens the browser named in BROWSER (firefox, chrome or a path to Chrome), or else the first one found.

    downloads is where it keeps files; youtube is the site that answers in place of www.youtube.com."""
    chromes = ("google-chrome", "google-chrome-stable", "chromium", "chromium-browser")
    want = os.environ.get("BROWSER", "")
    if want == "firefox" or not want and shutil.which("firefox"):
        prefs = {"network.dns.localDomains": "www.youtube.com", "network.stricttransportsecurity.preloadlist": False,
                 "dom.security.https_first": False} if youtube else {}
        if downloads:
            prefs |= {"browser.download.folderList": 2, "browser.download.dir": str(downloads)}
        ff = Firefox(tmp, **prefs)
        ff.youtube_url = youtube and youtube.url.replace("127.0.0.1", "www.youtube.com")
        return ff
    exe = next(filter(None, map(shutil.which, chromes if want in ("", "chrome") else (want,))), None)
    if not exe:
        raise SystemExit(f"FAILED: no {want or 'Firefox or Chrome'} found. Set BROWSER to firefox, chrome or the path to Chrome.")
    c = Chrome(tmp, exe, downloads, youtube)
    c.youtube_url = "https://www.youtube.com"
    return c


class App:
    """The real program built with Wails' server mode, so its window is a page."""

    def __init__(self, tmp, **settings):
        self.home, self.api, self.ui = Path(tmp, "home"), free_port(), free_port()
        self.home.mkdir()
        base = {"folder": str(Path(tmp, "dl")), "proxyMode": "none", "notify": False, "clipboard": False, "port": self.api, **settings}
        (self.home / "state.json").write_text(json.dumps({"settings": base}))
        exe = os.environ.get("DOWNLOOP_SERVER_BIN")
        if not exe:
            exe = str(Path(tmp, "downloop-server"))
            subprocess.run(["go", "build", "-tags", "production server", "-o", exe, "./cmd/downloop"], cwd=ROOT, check=True, env={**os.environ, "CGO_ENABLED": "0"})
        self.exe = exe
        self.env = {**os.environ, "DOWNLOOP_HOME": str(self.home), "WAILS_SERVER_PORT": str(self.ui), "WAILS_SERVER_HOST": "127.0.0.1",
                    "PATH": f"{ROOT / 'e2e/fake'}{os.pathsep}{os.environ['PATH']}", "WAYLAND_DISPLAY": "test", "TEST_CLIPBOARD": str(self.home / "clip")}
        (self.home / "clip").write_bytes(b"already there\0")
        self.proc = subprocess.Popen([exe], env=self.env, stdout=subprocess.DEVNULL)
        until(lambda: subprocess.run([exe, "-version"], capture_output=True).returncode == 0 and self.answers(), "the app answers")
        self.url = f"http://127.0.0.1:{self.ui}/"
        self.token = (self.home / "token").read_text()

    def copy(self, text):
        with open(self.home / "clip", "ab") as f:
            f.write(text.encode() + b"\0")

    def answers(self):
        try:
            socket.create_connection(("127.0.0.1", self.ui), 1).close()
            return (self.home / "token").exists()
        except OSError:
            return False


def stop(*procs):
    for p in procs:
        if p and p.poll() is None:
            p.terminate()
            try:
                p.wait(10)
            except subprocess.TimeoutExpired:
                p.kill()

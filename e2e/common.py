"""Shared by the end-to-end tests: a small test site, Firefox control and the app in server mode."""
import base64, hashlib, http.server, json, os, random, shutil, socket, subprocess, tempfile, threading, time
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
        self.log, self.rate, self.routes = [], 0, {}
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


class App:
    """The real program built with Wails' server mode, so its window is a page."""

    def __init__(self, tmp, **settings):
        self.home, self.api, self.ui = Path(tmp, "home"), free_port(), free_port()
        self.home.mkdir()
        base = {"folder": str(Path(tmp, "dl")), "proxyMode": "none", "notify": False, "clipboard": False, "port": self.api, **settings}
        (self.home / "state.json").write_text(json.dumps({"settings": base}))
        exe = os.environ.get("LANEHAUL_SERVER_BIN")
        if not exe:
            exe = str(Path(tmp, "lanehaul-server"))
            subprocess.run(["go", "build", "-tags", "production server", "-o", exe, "./cmd/lanehaul"], cwd=ROOT, check=True, env={**os.environ, "CGO_ENABLED": "0"})
        self.exe = exe
        self.env = {**os.environ, "LANEHAUL_HOME": str(self.home), "WAILS_SERVER_PORT": str(self.ui), "WAILS_SERVER_HOST": "127.0.0.1",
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

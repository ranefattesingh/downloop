"""Loopback API used by the browser extension and by `sluice <link>`.

Every request needs the pairing token. There are no CORS headers, so web pages cannot call it, and
the Host check stops DNS rebinding.
"""
from __future__ import annotations

import hmac
import json
import secrets
import threading
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from . import __version__

HEADER = "X-Sluice-Token"


def load_token(home):
    path = home / "token"
    if not path.exists():
        path.touch(0o600)
        path.write_text(secrets.token_urlsafe(24))
    return path.read_text().strip()


class ApiServer:
    def __init__(self, home, port, handler):
        """`handler(action, payload)` returns a JSON-able dict; ValueError becomes a 400."""
        token = load_token(home)

        class Handler(BaseHTTPRequestHandler):
            timeout = 10

            def _reply(self, code, body):
                raw = json.dumps(body).encode()
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def _allowed(self):
                host = self.headers.get("Host", "").rsplit(":", 1)[0]
                given = self.headers.get(HEADER, "").encode("latin-1", "replace")
                if host in ("127.0.0.1", "localhost") and hmac.compare_digest(given, token.encode()):
                    return True
                self._reply(403, {"error": "Not paired"})
                return False

            def do_GET(self):
                if self._allowed():
                    if self.path == "/v1/ping":
                        self._reply(200, {"app": "Sluice", "version": __version__,
                                          **handler("ping", {})})
                    else:
                        self._reply(404, {"error": "Unknown address"})

            def do_POST(self):
                if not self._allowed():
                    return
                try:
                    size = int(self.headers.get("Content-Length", 0))
                    if size > 4_000_000:
                        return self._reply(413, {"error": "Too large"})
                    body = json.loads(self.rfile.read(size) or b"{}")
                    action = self.path.removeprefix("/v1/")
                    if action not in ("add", "batch", "media", "show") or not isinstance(body, dict):
                        return self._reply(404, {"error": "Unknown address"})
                    self._reply(200, handler(action, body))
                except (ValueError, TypeError, KeyError) as e:
                    self._reply(400, {"error": str(e)})

            def log_message(self, *args):
                pass

        self.httpd = ThreadingHTTPServer(("127.0.0.1", port), Handler)
        self.httpd.daemon_threads = True
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()

    @property
    def port(self):
        return self.httpd.server_address[1]

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()


def call(home, port, action, payload=None):
    """Talk to a running Sluice. Returns None when there is none."""
    if not (home / "token").exists():
        return None
    data = None if payload is None else json.dumps(payload).encode()
    req = urllib.request.Request(f"http://127.0.0.1:{port}/v1/{action}", data,
                                 {HEADER: load_token(home), "Content-Type": "application/json"})
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    try:
        with opener.open(req, timeout=5) as r:
            return json.load(r)
    except OSError:
        return None

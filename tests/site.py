"""A misbehaving web server for tests."""
import base64
import hashlib
import random
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

DATA = random.Random(7).randbytes(6_000_000)
SHA = hashlib.sha256(DATA).hexdigest()


class Site:
    def __init__(self):
        self.log, self.live, self.peak = [], 0, 0
        self.lock = threading.Lock()
        self.etag = '"v1"'
        self.drops = 0
        self.rate = 0            # bytes/s per connection
        self.routes = {}
        site = self

        class H(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *a):
                pass

            def do_GET(self):
                with site.lock:
                    site.live += 1
                    site.peak = max(site.peak, site.live)
                    site.log.append((self.path, dict(self.headers)))
                try:
                    self.route()
                except (BrokenPipeError, ConnectionResetError):
                    pass
                finally:
                    self.close_connection = True
                    with site.lock:
                        site.live -= 1

            def simple(self, code, body=b"", **headers):
                self.send_response(code)
                for k, v in headers.items():
                    self.send_header(k.replace("_", "-"), v)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def body(self, data, rate=0):
                step = 16384
                for i in range(0, len(data), step):
                    self.wfile.write(data[i:i + step])
                    if rate or site.rate:
                        time.sleep(step / (rate or site.rate))

            def route(self):
                path = self.path.split("?")[0]
                if path in site.routes:
                    body, ctype = site.routes[path]
                    return self.simple(200, body, Content_Type=ctype)
                if path == "/redirect":
                    return self.simple(302, Location="/file.bin")
                if path == "/away":
                    return self.simple(302, Location=f"http://localhost:{site.port}/file.bin")
                if path == "/busy" and site.live > 2:
                    return self.simple(503)
                if path == "/private" and self.headers.get("Authorization") != \
                        "Basic " + base64.b64encode(b"ann:pw").decode():
                    return self.simple(401)
                if path == "/missing":
                    return self.simple(404)
                if path == "/chunked":
                    self.send_response(200)
                    self.send_header("Transfer-Encoding", "chunked")
                    self.send_header("Content-Disposition", "attachment; filename*=UTF-8''na%C3%AFve.dat")
                    self.end_headers()
                    for i in range(0, len(DATA), 50000):
                        part = DATA[i:i + 50000]
                        self.wfile.write(b"%x\r\n" % len(part) + part + b"\r\n")
                    self.wfile.write(b"0\r\n\r\n")
                    return
                if path == "/plain":
                    return self.simple(200, DATA)
                rng = self.headers.get("Range")
                changed = self.headers.get("If-Range", site.etag) != site.etag
                start, end = 0, len(DATA)
                if rng and not changed:
                    a, b = rng.split("=")[1].split("-")
                    start, end = int(a), int(b) + 1 if b else len(DATA)
                    self.send_response(206)
                    self.send_header("Content-Range", f"bytes {start}-{end - 1}/{len(DATA)}")
                else:
                    self.send_response(200)
                self.send_header("ETag", site.etag)
                self.send_header("Content-Length", str(end - start))
                self.end_headers()
                with site.lock:
                    drop = site.drops > 0
                    site.drops -= drop
                self.body(DATA[start:start + 200_000] if drop else DATA[start:end])

        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), H)
        self.httpd.daemon_threads = True
        self.port = self.httpd.server_address[1]
        self.url = f"http://127.0.0.1:{self.port}"
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()

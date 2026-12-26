"""FTP, proxies and streaming video, each against a small local server."""
import functools
import http.server
import shutil
import socket
import socketserver
import struct
import subprocess
import threading
import unittest
from pathlib import Path

from sluice.engine import media
from tests.site import DATA
from tests.test_engine import Base


class Serve:
    def __init__(self, handler):
        class S(socketserver.ThreadingTCPServer):
            allow_reuse_address = daemon_threads = True
        self.srv = S(("127.0.0.1", 0), handler)
        self.port = self.srv.server_address[1]
        self.seen = self.srv.seen = []
        threading.Thread(target=self.srv.serve_forever, daemon=True).start()

    def close(self):
        self.srv.shutdown()
        self.srv.server_close()


class FtpHandler(socketserver.StreamRequestHandler):
    def handle(self):
        rest, passive = 0, None

        def say(t):
            self.wfile.write((t + "\r\n").encode())
        say("220 hi")
        for raw in self.rfile:
            cmd, _, arg = raw.decode().strip().partition(" ")
            self.server.seen.append((cmd, arg))
            if cmd == "USER":
                say("331 password")
            elif cmd == "PASS":
                say("230 ok")
            elif cmd == "TYPE":
                say("200 ok")
            elif cmd == "SIZE":
                say(f"213 {len(DATA)}")
            elif cmd == "MDTM":
                say("213 20260101000000")
            elif cmd == "REST":
                rest = int(arg)
                say("350 ok")
            elif cmd in ("PASV", "EPSV"):
                passive = socket.create_server(("127.0.0.1", 0))
                p = passive.getsockname()[1]
                say(f"227 ok (127,0,0,1,{p >> 8},{p & 255})" if cmd == "PASV" else f"229 ok (|||{p}|)")
            elif cmd == "RETR":
                say("150 go")
                conn, _ = passive.accept()
                try:
                    conn.sendall(DATA[rest:])
                except OSError:
                    pass
                conn.close()
                passive.close()
                try:
                    say("226 done")
                except OSError:
                    return
            else:
                say("502 no")


def pipe(a, b):
    def one(x, y):
        try:
            while d := x.recv(65536):
                y.sendall(d)
        except OSError:
            pass
        for s in (x, y):
            try:
                s.shutdown(2)
            except OSError:
                pass
    t = threading.Thread(target=one, args=(a, b), daemon=True)
    t.start()
    one(b, a)
    t.join()


class SocksHandler(socketserver.BaseRequestHandler):
    def handle(self):
        s = self.request
        s.recv(2 + 2)
        s.sendall(b"\x05\x02")
        n = s.recv(2)[1]
        user = s.recv(n)
        password = s.recv(s.recv(1)[0])
        s.sendall(b"\x01\x00")
        host = s.recv(5)[4]
        host = s.recv(host).decode()
        port = struct.unpack(">H", s.recv(2))[0]
        self.server.seen.append((user, password, host))
        s.sendall(b"\x05\x00\x00\x01\0\0\0\0\0\0")
        with socket.create_connection(("127.0.0.1", port)) as up:
            pipe(s, up)


class HttpProxyHandler(socketserver.BaseRequestHandler):
    def handle(self):
        head = b""
        while b"\r\n\r\n" not in head:
            head += self.request.recv(4096)
        line = head.split(b"\r\n")[0].decode()
        self.server.seen.append((line, b"Proxy-Authorization: Basic" in head))
        host = line.split()[1].split("/")[2]
        with socket.create_connection(host.split(":")) as up:
            up.sendall(head.replace(b"http://" + host.encode(), b"", 1))
            pipe(self.request, up)


class Protocols(Base):
    def serve(self, handler):
        s = Serve(handler)
        self.addCleanup(s.close)
        return s

    def test_ftp(self):
        ftp = self.serve(FtpHandler)
        dl = self.m.add(f"ftp://127.0.0.1:{ftp.port}/pub/file.bin", limit=20_000_000)
        self.wait(dl)
        self.good(dl)
        self.assertGreater(sum(c == "RETR" for c, _ in ftp.seen), 2)

    def test_socks5(self):
        p = self.serve(SocksHandler)
        self.m.apply_settings(proxy_mode="manual", proxy_url=f"socks5://me:secret@127.0.0.1:{p.port}")
        dl = self.m.add(f"http://files.invalid:{self.site.port}/file.bin")
        self.wait(dl)
        self.good(dl)
        self.assertEqual(p.seen[0], (b"me", b"secret", "files.invalid"))

    def test_http_proxy(self):
        p = self.serve(HttpProxyHandler)
        self.m.apply_settings(proxy_mode="manual", proxy_url=f"http://me:pw@127.0.0.1:{p.port}")
        dl = self.m.add(self.site.url + "/file.bin")
        self.wait(dl)
        self.good(dl)
        self.assertTrue(p.seen[0][0].startswith("GET http://127.0.0.1") and p.seen[0][1])

    @unittest.skipUnless(media.available() and shutil.which("ffmpeg"), "needs yt-dlp and ffmpeg")
    def test_hls_video(self):
        web = Path(self.tmp.name) / "web"
        web.mkdir()
        subprocess.run(["ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=s=320x240:d=6", "-f", "lavfi",
                        "-i", "sine=d=6", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-g", "25", "-hls_time", "1",
                        "-hls_list_size", "0", str(web / "show.m3u8")], check=True)
        quiet = type("H", (http.server.SimpleHTTPRequestHandler,), {"log_message": lambda *a: None})
        srv = self.serve(functools.partial(quiet, directory=str(web)))
        url = f"http://127.0.0.1:{srv.port}/show.m3u8"
        info = media.list_formats(url, self.m.net)
        self.assertTrue(info["formats"])
        dl = self.m.add(url, kind="media", media_format=info["formats"][0]["id"], filename="My show 100%.mp4")
        self.wait(dl)
        self.assertEqual(dl.filename, "My show 100%.mp4")
        out = subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0",
                              dl.path], capture_output=True, text=True, check=True).stdout
        self.assertAlmostEqual(float(out), 6, delta=0.5)


del Base
if __name__ == "__main__":
    unittest.main()

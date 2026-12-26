import hashlib
import io
import os
import tempfile
import threading
import time
import unittest
import urllib.error
import urllib.request
import zipfile
from datetime import datetime
from pathlib import Path

from sluice.engine import naming
from sluice.engine.grabber import crawl
from sluice.engine.manager import Manager
from sluice.engine.net import NetConfig, normalize_url
from sluice.engine.zipview import list_zip
from sluice.server import ApiServer, call
from tests.site import DATA, SHA, Site


class Base(unittest.TestCase):
    def setUp(self):
        self.site = Site()
        self.tmp = tempfile.TemporaryDirectory()
        self.events = []
        self.m = self.open()

    def open(self):
        m = Manager(Path(self.tmp.name) / "home", lambda e, d: self.events.append(e))
        m.apply_settings(folder=self.tmp.name + "/dl", proxy_mode="none")
        return m

    def tearDown(self):
        self.m.close()
        self.site.close()
        self.tmp.cleanup()

    def wait(self, dl, *states, timeout=40):
        states = states or ("done",)
        end = time.time() + timeout
        while time.time() < end:
            if dl.status in states and dl.id not in self.m.tasks:
                return
            if dl.status == "error" and "error" not in states:
                self.fail(dl.error)
            time.sleep(0.02)
        self.fail(f"still {dl.status} {dl.received}/{dl.total}")

    def until(self, test, timeout=20):
        end = time.time() + timeout
        while not test():
            self.assertLess(time.time(), end, "timed out")
            time.sleep(0.02)

    def good(self, dl):
        self.assertEqual(hashlib.sha256(Path(dl.path).read_bytes()).hexdigest(), SHA)
        self.assertEqual([p for p in Path(self.tmp.name, "dl").rglob(".sluice-*")], [])


class Transfers(Base):
    def test_segments(self):
        self.site.rate = 1_500_000
        dl = self.m.add(self.site.url + "/file.bin")
        self.wait(dl)
        self.good(dl)
        self.assertGreaterEqual(self.site.peak, 6)

    def test_chunked_unknown_size(self):
        dl = self.m.add(self.site.url + "/chunked")
        self.wait(dl)
        self.good(dl)
        self.assertEqual(dl.filename, "naïve.dat")
        self.assertEqual(len(self.site.log), 1)  # fetched once, not over and over

    def test_no_ranges(self):
        dl = self.m.add(self.site.url + "/plain")
        self.wait(dl)
        self.good(dl)
        self.assertFalse(dl.resumable)

    def test_drops(self):
        self.site.drops = 6
        dl = self.m.add(self.site.url + "/file.bin")
        self.wait(dl)
        self.good(dl)

    def test_server_refuses_extra_connections(self):
        self.site.rate = 3_000_000
        dl = self.m.add(self.site.url + "/busy")
        self.wait(dl)
        self.good(dl)

    def test_pause_resume_across_sessions(self):
        self.site.rate = 400_000
        dl = self.m.add(self.site.url + "/file.bin")
        self.until(lambda: dl.received > 1_000_000)
        began = time.time()
        self.m.pause(dl.id)
        self.wait(dl, "paused")
        self.assertLess(time.time() - began, 2)
        kept = dl.received
        self.m.close()
        self.m = self.open()
        dl = self.m.items[dl.id]
        self.assertEqual(dl.received, kept)
        self.site.log.clear()
        self.site.rate = 0
        self.m.start(dl.id)
        self.wait(dl)
        self.good(dl)
        self.assertTrue(all("If-Range" in h for _, h in self.site.log))

    def test_resumes_on_start(self):
        self.site.rate = 400_000
        dl = self.m.add(self.site.url + "/file.bin")
        self.until(lambda: dl.received > 500_000)
        self.m.close()
        self.site.rate = 0
        self.m = self.open()
        dl = self.m.items[dl.id]
        self.wait(dl)
        self.good(dl)

    def test_changed_file_is_not_mixed(self):
        self.site.rate = 400_000
        dl = self.m.add(self.site.url + "/file.bin")
        self.until(lambda: dl.received > 500_000)
        self.m.pause(dl.id)
        self.wait(dl, "paused")
        self.site.etag = '"v2"'
        self.m.start(dl.id)
        self.wait(dl, "error")
        self.assertIn("changed", dl.error)
        self.site.rate = 0
        self.m.restart(dl.id)
        self.wait(dl)
        self.good(dl)

    def test_refresh_link_keeps_progress(self):
        self.site.rate = 400_000
        dl = self.m.add(self.site.url + "/file.bin")
        self.until(lambda: dl.received > 1_000_000)
        self.m.pause(dl.id)
        self.wait(dl, "paused")
        self.site.log.clear()
        self.m.refresh_url(dl.id, self.site.url + "/file.bin?token=new")
        self.site.rate = 0
        self.m.start(dl.id)
        self.wait(dl)
        self.good(dl)
        self.assertTrue(all("token=new" in p and h["Range"] != "bytes=0-" for p, h in self.site.log))

    def test_errors_and_login(self):
        dl = self.m.add(self.site.url + "/missing")
        self.wait(dl, "error")
        self.assertIn("404", dl.error)
        dl = self.m.add(self.site.url + "/private")
        self.wait(dl, "error")
        self.m.apply_settings(logins=[{"host": "127.0.0.1", "user": "ann", "password": "pw"}])
        self.m.start(dl.id)
        self.wait(dl)
        self.good(dl)

    def test_cookies_stay_on_their_host(self):
        dl = self.m.add(self.site.url + "/away", cookies="s=1", user="ann", password="pw")
        self.wait(dl)
        for path, headers in self.site.log:
            self.assertEqual("Cookie" in headers, path == "/away")
            self.assertEqual("Authorization" in headers, path == "/away")

    def test_checksum(self):
        dl = self.m.add(self.site.url + "/file.bin", checksum=SHA)
        self.wait(dl)
        dl = self.m.add(self.site.url + "/file.bin", checksum="sha256:" + "0" * 64)
        self.wait(dl, "error")
        self.assertIn("mismatch", dl.error)

    def test_limits(self):
        self.m.apply_settings(limit=3_000_000, limit_on=True)
        began = time.time()
        dl = self.m.add(self.site.url + "/file.bin")
        self.wait(dl)
        self.good(dl)
        self.assertTrue(1.6 < time.time() - began < 3.5, time.time() - began)

    def test_same_name_twice(self):
        a = self.m.add(self.site.url + "/file.bin")
        b = self.m.add(self.site.url + "/file.bin")
        self.wait(a)
        self.wait(b)
        self.assertNotEqual(a.path, b.path)

    def test_remove_cleans_up(self):
        self.site.rate = 400_000
        dl = self.m.add(self.site.url + "/file.bin")
        self.until(lambda: dl.received > 100_000)
        self.m.remove(dl.id)
        self.assertEqual([p for p in Path(self.tmp.name, "dl").rglob("*") if p.is_file()], [])


class Queues(Base):
    def test_order_concurrency_and_finish(self):
        self.site.rate = 4_000_000
        dls = [self.m.add(f"{self.site.url}/f{i}.bin", start=False, connections=1) for i in range(4)]
        self.m.move(dls[3].id, -1)
        self.assertEqual([d.id for d in self.m.waiting("Main")], [1, 2, 4, 3])
        self.m.queue("Main")["concurrent"] = 1
        self.m.start_queue("Main")
        for d in dls:
            self.wait(d)
        self.assertEqual(self.site.peak, 1)
        self.assertEqual([p for p, _ in self.site.log], ["/f0.bin", "/f1.bin", "/f3.bin", "/f2.bin"])
        self.until(lambda: "queue_finished" in self.events)

    def test_schedule(self):
        self.site.rate = 300_000
        dl = self.m.add(self.site.url + "/file.bin", start=False, queue="Overnight")
        q = self.m.queue("Overnight")
        q.update(scheduled=True, start="01:00", stop="02:00", days=[0])
        self.m._quit.set()          # drive the clock by hand
        self.m._ticker.join()
        self.m._quit.clear()
        self.m.tick(datetime(2026, 12, 29, 1, 0))   # Tuesday: not a chosen day
        self.assertEqual(dl.status, "queued")
        self.m.tick(datetime(2026, 12, 28, 1, 0))   # Monday
        self.assertEqual(dl.status, "active")
        self.m.tick(datetime(2026, 12, 28, 2, 0))
        self.assertEqual(dl.status, "queued")
        self.assertFalse(q["running"])


class Pieces(Base):
    def test_names(self):
        self.assertEqual(naming.guess_name("http://x/a%20b.zip?q=1"), "a b.zip")
        self.assertEqual(naming.guess_name("http://x/", {"content-disposition": 'attachment; filename="../../etc/passwd"'}), "passwd")
        self.assertEqual(naming.guess_name("http://x/get", {"content-type": "application/pdf"}), "get.pdf")
        self.assertEqual(naming.safe_name("..."), "download")
        self.assertEqual(naming.expand_pattern("http://x/[08-10].jpg"), ["http://x/08.jpg", "http://x/09.jpg", "http://x/10.jpg"])
        self.assertEqual(len(naming.expand_pattern("http://x/[a-c][1-4]")), 12)
        self.assertEqual(normalize_url(" x.org/a b "), "https://x.org/a%20b")
        for bad in ("file:///etc/passwd", "javascript:alert(1)", "http://"):
            self.assertRaises(ValueError, normalize_url, bad)

    def test_grabber(self):
        html = "text/html"
        self.site.routes = {
            "/": (b'<a href="/a.pdf">x</a><a href="two.html">y</a><img src=i.png><a href="/secret/">s</a>', html),
            "/two.html": (b'<a href="b.pdf">x</a><a href="/">home</a>', html),
            "/secret/": (b'<a href="c.pdf">x</a>', html),
            "/robots.txt": (b"User-agent: *\nDisallow: /secret/", "text/plain")}
        net = NetConfig(proxy_mode="none")
        found = crawl(net, self.site.url, depth=2, exts=["pdf"])
        self.assertEqual([u.rsplit("/", 1)[1] for u in found], ["a.pdf", "b.pdf"])
        self.assertEqual(len(crawl(net, self.site.url, depth=0)), 2)

    def test_api_needs_token_and_local_host(self):
        got = []
        api = ApiServer(self.m.home, 0, lambda a, p: got.append((a, p)) or {})
        try:
            self.assertEqual(call(self.m.home, api.port, "ping")["app"], "Sluice")
            call(self.m.home, api.port, "add", {"url": "http://x/y"})
            self.assertEqual(got[-1], ("add", {"url": "http://x/y"}))
            token = (self.m.home / "token").read_text()
            for headers in ({}, {"X-Sluice-Token": "no"}, {"X-Sluice-Token": token, "Host": "evil.example"}):
                req = urllib.request.Request(f"http://127.0.0.1:{api.port}/v1/ping", headers=headers)
                with self.assertRaises(urllib.error.HTTPError) as e:
                    urllib.request.urlopen(req)
                self.assertEqual(e.exception.code, 403)
        finally:
            api.close()

    def test_zip_preview(self):
        import tests.site as s
        buf = io.BytesIO()
        with zipfile.ZipFile(buf, "w") as z:
            z.writestr("big.bin", os.urandom(3_000_000))
            z.writestr("notes/read me.txt", "hi")
        old, s.DATA = s.DATA, buf.getvalue()
        try:
            rows = list_zip(NetConfig(proxy_mode="none"), self.site.url + "/z.zip")
        finally:
            s.DATA = old
        self.assertEqual([r[0] for r in rows], ["big.bin", "notes/read me.txt"])


if __name__ == "__main__":
    unittest.main()

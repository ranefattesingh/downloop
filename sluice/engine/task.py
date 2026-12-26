"""One download: dynamic segmentation, retry, resume, throttling, verification."""
from __future__ import annotations

import hashlib
import http.client
import os
import shutil
import threading
import time
import zlib
from collections import deque
from dataclasses import asdict, dataclass, field, fields

from . import naming
from .net import HttpError, NetError, open_url, parse_content_range

CHUNK = 64 * 1024
MIN_SPLIT = 512 * 1024  # a split leaves each half at least 256 KiB, well above one CHUNK

QUEUED, ACTIVE, PAUSED, DONE, ERROR = "queued", "active", "paused", "done", "error"


@dataclass
class Download:
    id: int = 0
    url: str = ""
    kind: str = "file"            # file | media
    filename: str = ""            # empty until known
    folder: str = ""              # empty = decided by category
    category: str = ""
    queue: str = "Main"
    status: str = PAUSED
    phase: str = ""
    error: str = ""
    total: int | None = None
    received: int = 0
    segments: list = field(default_factory=list)  # [[pos, end, start], ...]
    resumable: bool | None = None
    etag: str = ""
    modified: str = ""
    final_url: str = ""
    path: str = ""                # finished file
    part: str = ""                # partial file
    referer: str = ""
    cookies: str = ""
    user_agent: str = ""
    user: str = ""
    password: str = ""
    connections: int = 8
    limit: int = 0                # bytes/s, 0 = none
    checksum: str = ""            # "sha256:..." or bare hex
    media_format: str = ""
    note: str = ""
    added: float = 0.0
    finished: float = 0.0
    elapsed: float = 0.0
    order: float = 0.0

    def dump(self):
        return asdict(self)

    @classmethod
    def load(cls, data):
        known = {f.name for f in fields(cls)}
        return cls(**{k: v for k, v in data.items() if k in known})


class Stopped(Exception):
    pass


class Fatal(Exception):
    pass


class RangeIgnored(NetError):
    pass


class Bucket:
    """Rate limiter shared by threads: each caller books the next free time slot."""

    def __init__(self, rate=0):
        self.rate = rate
        self._next = 0.0
        self._lock = threading.Lock()

    def take(self, n, stop):
        rate = self.rate
        if rate <= 0:
            return
        with self._lock:
            now = time.monotonic()
            begin = max(self._next, now)
            self._next = begin + n / rate
        if begin > now and stop.wait(begin - now):
            raise Stopped


class Segment:
    __slots__ = ("start", "pos", "end", "busy")

    def __init__(self, start, end, pos=None):
        self.start, self.end, self.pos, self.busy = start, end, start if pos is None else pos, False

    @property
    def left(self):
        return self.end - self.pos


class Task:
    """Runs a Download in background threads. `env` gives net, buckets, save() and folder_for()."""

    def __init__(self, dl, env):
        self.dl = dl
        self.env = env
        self.stop_event = threading.Event()
        self.bucket = Bucket(dl.limit)
        self.lock = threading.RLock()
        self.segs = [Segment(s[2], s[1], s[0]) for s in dl.segments]
        self.open = {}            # thread id -> Response or socket, for abort()
        self.workers = 0
        self.cap = max(1, min(32, dl.connections))
        self.failure = None
        self.fd = None
        self.decoder = None
        self.samples = deque([(time.monotonic(), dl.received)], maxlen=24)
        self.thread = threading.Thread(target=self._run, daemon=True, name=f"dl-{dl.id}")

    # -- control ---------------------------------------------------------------------------
    def start(self):
        self.dl.status, self.dl.phase, self.dl.error = ACTIVE, "Connecting", ""
        self.thread.start()

    def stop(self):
        self.stop_event.set()
        with self.lock:
            for resp in list(self.open.values()):
                try:
                    resp.abort() if hasattr(resp, "abort") else resp.shutdown(2)
                except (OSError, ValueError):
                    pass

    def join(self, timeout=None):
        if self.thread.ident:
            self.thread.join(timeout)

    @property
    def speed(self):
        s = list(self.samples)
        if len(s) < 2 or s[-1][0] - s[0][0] < 0.2:
            return 0.0
        return max(0.0, (s[-1][1] - s[0][1]) / (s[-1][0] - s[0][0]))

    def lanes(self):
        """(start, pos, end, busy) per segment, for the segment map."""
        with self.lock:
            return [(s.start, s.pos, s.end, s.busy) for s in self.segs]

    # -- main thread of the download ---------------------------------------------------------
    def _run(self):
        dl, began, before = self.dl, time.monotonic(), self.dl.elapsed
        try:
            self._transfer(began, before)
            self._finish()
            dl.status, dl.phase, dl.finished = DONE, "", time.time()
        except Stopped:
            dl.status, dl.phase = PAUSED, ""
        except Exception as e:
            self.stop()
            dl.status, dl.phase = ERROR, ""
            dl.error = str(e) or type(e).__name__
        finally:
            if self.fd is not None:
                if dl.status != DONE:
                    self._checkpoint()
                os.close(self.fd)
                self.fd = None
            dl.elapsed = before + time.monotonic() - began
            self.env.save(dl)
            self.env.ended(self)

    def _transfer(self, began, before):
        dl, first = self.dl, None
        if not (self.segs and dl.resumable and dl.part and os.path.exists(dl.part)):
            first = self._probe()
        else:
            self.fd = os.open(dl.part, os.O_RDWR)
        dl.phase = "Downloading"
        saved = time.monotonic()
        while True:
            self._spawn(first)
            first = None
            if self.stop_event.wait(0.2):
                self._drain()
                raise Stopped
            with self.lock:
                dl.received = self._received()
                failure, idle = self.failure, self.workers == 0
                complete = all(s.left <= 0 for s in self.segs) if dl.total is not None else False
            now = time.monotonic()
            self.samples.append((now, dl.received))
            dl.elapsed = before + now - began
            if failure:
                self.stop()
                self._drain()
                raise failure
            if idle and (complete or dl.total is None and self.eof):
                break
            if now - saved > 2:
                self._checkpoint()
                saved = now

    def _drain(self):
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            with self.lock:
                if not self.workers:
                    return
            time.sleep(0.02)

    def _received(self):
        return sum(s.pos - s.start for s in self.segs)

    def _checkpoint(self):
        """Record progress only for bytes already flushed, so a crash never overstates it."""
        with self.lock:
            snap = [[s.pos, s.end, s.start] for s in self.segs]
            received = self._received()
        try:
            os.fdatasync(self.fd)
        except OSError:
            return
        self.dl.segments, self.dl.received = snap, received
        self.env.save(self.dl)

    # -- opening -----------------------------------------------------------------------------
    def _headers(self):
        d = self.dl
        return {"Referer": d.referer, "Cookie": d.cookies, "User-Agent": d.user_agent}

    def _open(self, rng, if_range=None):
        d = self.dl
        me = threading.get_ident()

        def track(sock):
            with self.lock:
                self.open[me] = sock
            if self.stop_event.is_set():
                raise Stopped
        try:
            resp = open_url(self.env.net, d.final_url or d.url, self._headers(), rng, if_range,
                            on_socket=track, login=(d.user, d.password) if d.user else None,
                            origin=d.url)
        except NetError:
            if self.stop_event.is_set():
                raise Stopped from None
            d.final_url = ""  # signed CDN links expire: go through the original link next time
            raise
        with self.lock:
            self.open[me] = resp
        if self.stop_event.is_set():
            resp.close()
            raise Stopped
        return resp

    def _probe(self):
        """First request. Its body is kept and becomes the first segment's stream."""
        dl, tries = self.dl, 0
        dl.final_url = ""
        while True:
            try:
                try:
                    resp = self._open((0, None))
                except HttpError as e:
                    if e.status not in (400, 416, 501):
                        raise
                    resp = self._open(None)
                break
            except NetError as e:
                tries += 1
                permanent = isinstance(e, HttpError) and 400 <= e.status < 500 \
                    and e.status not in (408, 425, 429)
                if permanent or tries > self.env.max_retries:
                    raise Fatal(explain(e)) from e
                self._backoff(tries, e)
        h = resp.headers
        dl.final_url = resp.url
        rng = parse_content_range(h.get("content-range")) if resp.status == 206 else None
        if rng and rng[0] == 0 and rng[2] is not None:
            dl.total, dl.resumable = rng[2], True
        else:
            length = h.get("content-length", "")
            dl.total, dl.resumable = int(length) if length.isdigit() else None, False
        if not dl.filename:
            dl.filename = naming.guess_name(resp.url, h)
        encoding = h.get("content-encoding", "").lower()
        if encoding in ("gzip", "x-gzip", "deflate") and not dl.filename.lower().endswith((".gz", ".tgz")):
            self.decoder = zlib.decompressobj(47)
            dl.total, dl.resumable = None, False
        etag = h.get("etag", "")
        dl.etag = "" if etag.startswith("W/") else etag
        dl.modified = h.get("last-modified", "")
        self.env.place(dl)
        os.makedirs(dl.folder, exist_ok=True)
        if dl.total and shutil.disk_usage(dl.folder).free < dl.total:
            resp.close()
            raise Fatal("Not enough free space on the disk")
        dl.part = os.path.join(dl.folder, f".sluice-{dl.id}.part")
        self.fd = os.open(dl.part, os.O_RDWR | os.O_CREAT | os.O_TRUNC, 0o644)
        if dl.total:
            os.ftruncate(self.fd, dl.total)
        self.eof = False
        self.segs = [Segment(0, dl.total if dl.total is not None else 1 << 62)]
        self.env.save(dl)
        return resp

    eof = False

    # -- workers -----------------------------------------------------------------------------
    def _claim(self):
        """An idle segment, else the tail half of the busiest one, else nothing."""
        idle = [s for s in self.segs if not s.busy and s.left > 0]
        if idle:
            seg = min(idle, key=lambda s: s.start)
        else:
            if not self.dl.resumable:
                return None
            big = max(self.segs, key=lambda s: s.left, default=None)
            if big is None or big.left < MIN_SPLIT:
                return None
            mid = big.pos + big.left // 2
            seg = Segment(mid, big.end)
            big.end = mid
            self.segs.insert(self.segs.index(big) + 1, seg)
        seg.busy = True
        return seg

    def _spawn(self, first):
        while True:
            with self.lock:
                if self.failure or self.workers >= self.cap or (not self.dl.resumable and self.workers):
                    return
                seg = self._claim()
                if seg is None:
                    return
                self.workers += 1
            threading.Thread(target=self._worker, args=(seg, first), daemon=True).start()
            first = None

    def _worker(self, seg, resp):
        me, tries = threading.get_ident(), 0
        try:
            while seg is not None:
                before = seg.pos
                try:
                    if resp is None:
                        resp = self._reopen(seg)
                    self._pump(seg, resp)
                except (NetError, OSError, http.client.HTTPException, zlib.error) as e:
                    if self.stop_event.is_set():
                        return
                    if isinstance(e, OSError) and e.errno in (28, 122, 5, 30):
                        raise Fatal(f"Could not write to the disk: {e.strerror}") from e
                    tries = 1 if seg.pos > before else tries + 1
                    if resp:
                        resp.close()
                        resp = None
                    if self._yield_slot(e, tries):
                        return
                    if isinstance(e, RangeIgnored):
                        raise Fatal("The file changed on the server, so it cannot be resumed. "
                                    "Use Start over.") from e
                    gone = isinstance(e, HttpError) and e.status in (401, 403, 404, 410)
                    if tries > (2 if gone else self.env.max_retries):
                        raise Fatal(explain(e)) from e
                    if not self.dl.resumable:
                        self._restart(seg)
                    self._backoff(tries, e)
                    continue
                resp.close()
                resp, tries = None, 0
                with self.lock:
                    seg.busy = False
                    seg = None if self.workers > self.cap else self._claim()
        except Stopped:
            pass
        except Exception as e:
            with self.lock:
                self.failure = self.failure or e
        finally:
            if resp:
                resp.close()
            with self.lock:
                if seg is not None:
                    seg.busy = False
                self.open.pop(me, None)
                self.workers -= 1

    def _yield_slot(self, e, tries):
        """Some servers refuse extra connections. Give this one up while others still work."""
        refused = isinstance(e, (HttpError, RangeIgnored)) or tries >= 3
        with self.lock:
            if refused and self.workers > 1:
                self.cap = max(1, min(self.cap, self.workers - 1))
                return True
        return False

    def _reopen(self, seg):
        dl = self.dl
        if not dl.resumable:
            return self._open(None)
        validator = "" if dl.url.startswith("ftp") else dl.etag or dl.modified
        with self.lock:
            rng = (seg.pos, seg.end)
        resp = self._open(rng, validator)
        got = parse_content_range(resp.headers.get("content-range"))
        if resp.status != 206 or not got or got[0] != rng[0] or got[2] not in (None, dl.total):
            resp.close()
            raise RangeIgnored("The server did not honour the requested range")
        if not dl.final_url:
            dl.final_url = resp.url
        return resp

    def _restart(self, seg):
        with self.lock:
            seg.pos = seg.start
        os.ftruncate(self.fd, self.dl.total or 0)
        if self.decoder:
            self.decoder = zlib.decompressobj(47)

    def _backoff(self, tries, e):
        wait = min(30, 0.5 * 2 ** min(tries, 6))
        if isinstance(e, HttpError) and e.retry_after:
            wait = min(60, max(wait, e.retry_after))
        if self.stop_event.wait(wait):
            raise Stopped

    def _pump(self, seg, resp):
        shared, own, stop = self.env.bucket, self.bucket, self.stop_event
        while True:
            if stop.is_set():
                raise Stopped
            if seg.left <= 0:
                return
            rate = min((r for r in (shared.rate, own.rate) if r > 0), default=0)
            data = resp.read(min(CHUNK, max(1024, rate // 20)) if rate else CHUNK)
            if stop.is_set() and not data:
                raise Stopped
            if not data:
                if self.dl.total is not None:
                    raise NetError("The connection closed early")
                if self.decoder and not self.decoder.eof:
                    raise NetError("The connection closed early")
                with self.lock:  # close the segment, or it would be claimed and fetched again
                    seg.end = seg.pos
                    self.eof = True
                return
            shared.take(len(data), stop)
            own.take(len(data), stop)
            if self.decoder:
                data = self.decoder.decompress(data)
            with self.lock:  # a split may have moved seg.end
                n = min(len(data), seg.left)
            view = memoryview(data)[:n]
            at = seg.pos
            while view:
                done = os.pwrite(self.fd, view, at)
                at += done
                view = view[done:]
            with self.lock:
                seg.pos += n

    # -- finishing ---------------------------------------------------------------------------
    def _finish(self):
        dl = self.dl
        with self.lock:
            dl.received = self._received()
        if dl.total is None:
            dl.total = dl.received
        os.ftruncate(self.fd, dl.total)
        os.fsync(self.fd)
        if dl.checksum:
            dl.phase = "Verifying"
            verify(dl.part, dl.checksum, self.stop_event)
        os.makedirs(dl.folder, exist_ok=True)
        with self.env.name_lock:
            path = naming.unique_path(os.path.join(dl.folder, dl.filename))
            shutil.move(dl.part, path)
        dl.path, dl.filename, dl.part, dl.segments = path, os.path.basename(path), "", []


def verify(path, checksum, stop=None):
    algo, _, want = checksum.strip().rpartition(":")
    want = want.strip().lower()
    algo = algo.lower().replace("-", "") or {32: "md5", 40: "sha1", 64: "sha256", 128: "sha512"}.get(len(want), "")
    if algo not in ("md5", "sha1", "sha256", "sha512"):
        raise Fatal("The checksum is not a valid MD5, SHA-1, SHA-256 or SHA-512 value")
    digest = hashlib.new(algo)
    with open(path, "rb") as f:
        while block := f.read(1 << 20):
            if stop is not None and stop.is_set():
                raise Stopped
            digest.update(block)
    if digest.hexdigest() != want:
        raise Fatal(f"Checksum mismatch: the file's {algo.upper()} is {digest.hexdigest()}")


def explain(e):
    if isinstance(e, HttpError):
        hint = {401: "The site needs a user name and password.",
                403: "Access denied. The link may have expired; use Refresh link.",
                404: "The file was not found on the server.",
                410: "The link has expired; use Refresh link."}.get(e.status)
        if hint:
            return f"{hint} ({e.status})"
    return str(e)

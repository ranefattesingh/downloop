"""Owns every download: storage, queues, the scheduler and global settings."""
from __future__ import annotations

import json
import os
import sqlite3
import subprocess
import threading
import time
from datetime import datetime
from pathlib import Path

from . import naming
from .media import MediaTask
from .net import DEFAULT_UA, NetConfig, normalize_url
from .task import ACTIVE, DONE, ERROR, PAUSED, QUEUED, Bucket, Download, Task


def default_download_dir():
    try:
        out = subprocess.run(["xdg-user-dir", "DOWNLOAD"], capture_output=True, text=True, timeout=3)
        path = out.stdout.strip()
        if path and path != str(Path.home()):
            return path
    except (OSError, subprocess.TimeoutExpired):
        pass
    return str(Path.home() / "Downloads")


def data_dir():
    base = os.environ.get("SLUICE_HOME")
    if base:
        return Path(base)
    return Path(os.environ.get("XDG_DATA_HOME") or Path.home() / ".local/share") / "sluice"


def new_queue(name, concurrent=3):
    return {"name": name, "concurrent": concurrent, "running": False, "scheduled": False,
            "start": "01:00", "stop": "", "days": [0, 1, 2, 3, 4, 5, 6], "on_finish": "none",
            "command": ""}


DEFAULTS = {
    "folder": "", "use_category_folders": True, "connections": 8, "max_retries": 10, "timeout": 30,
    "limit": 0, "limit_on": False, "user_agent": DEFAULT_UA, "proxy_mode": "system", "proxy_url": "",
    "logins": [], "categories": naming.DEFAULT_CATEGORIES, "clipboard": False, "notify": True,
    "ask_browser": True, "close_to_tray": True, "resume_on_start": True, "theme": "system",
    "scan_command": "", "port": 47615, "capture_min_kb": 512,
}


class Manager:
    """`listener(event, download)` is called from worker threads: done, error, queue_finished."""

    def __init__(self, home=None, listener=None):
        self.home = Path(home) if home else data_dir()
        self.home.mkdir(parents=True, exist_ok=True)
        os.chmod(self.home, 0o700)
        self.listener = listener or (lambda event, item: None)
        self.lock = threading.RLock()
        self.name_lock = threading.Lock()
        self.bucket = Bucket()
        self.tasks = {}
        self.items = {}
        path = self.home / "sluice.db"
        self.db = sqlite3.connect(path, check_same_thread=False, isolation_level=None)
        os.chmod(path, 0o600)  # holds site logins and cookies
        self.db.execute("PRAGMA journal_mode=WAL")
        self.db.execute("CREATE TABLE IF NOT EXISTS downloads(id INTEGER PRIMARY KEY, data TEXT NOT NULL)")
        self.db.execute("CREATE TABLE IF NOT EXISTS kv(key TEXT PRIMARY KEY, value TEXT NOT NULL)")
        kv = {k: json.loads(v) for k, v in self.db.execute("SELECT key, value FROM kv")}
        self.settings = {**DEFAULTS, **kv.get("settings", {})}
        self.settings["folder"] = self.settings["folder"] or default_download_dir()
        self.queues = kv.get("queues") or [new_queue("Main"), new_queue("Overnight", 1)]
        self.apply_settings(save=False)
        resume = []
        for (raw,) in self.db.execute("SELECT data FROM downloads ORDER BY id"):
            dl = Download.load(json.loads(raw))
            if dl.status == ACTIVE:
                dl.status, dl.phase = PAUSED, ""
                resume.append(dl.id)
            self.items[dl.id] = dl
        self._last_minute = None
        self._quit = threading.Event()
        self._ticker = threading.Thread(target=self._tick_loop, daemon=True)
        self._ticker.start()
        if self.settings["resume_on_start"]:
            for i in resume:
                self.start(i)

    # -- settings ----------------------------------------------------------------------------
    def apply_settings(self, save=True, **changes):
        with self.lock:
            self.settings.update(changes)
            s = self.settings
            self.net = NetConfig(s["proxy_mode"], s["proxy_url"], s["user_agent"] or DEFAULT_UA,
                                 float(s["timeout"]), s["logins"])
            self.max_retries = s["max_retries"]
            self.bucket.rate = s["limit"] if s["limit_on"] else 0
            if save:
                self._put("settings", s)

    def save_queues(self):
        with self.lock:
            self._put("queues", self.queues)

    def _put(self, key, value):
        self.db.execute("INSERT OR REPLACE INTO kv VALUES(?, ?)", (key, json.dumps(value)))

    # -- environment used by tasks -------------------------------------------------------------
    def save(self, dl):
        with self.lock:
            if dl.id in self.items:
                self.db.execute("INSERT OR REPLACE INTO downloads VALUES(?, ?)",
                                (dl.id, json.dumps(dl.dump())))

    def place(self, dl):
        """Fill in category and folder once the name is known."""
        if not dl.category:
            dl.category = "Video" if dl.kind == "media" else \
                naming.categorize(dl.filename, self.settings["categories"])
        if not dl.folder:
            dl.folder = self.folder_for(dl.category)

    def folder_for(self, category):
        root = self.settings["folder"]
        if self.settings["use_category_folders"]:
            for cat in self.settings["categories"]:
                if cat["name"] == category:
                    return os.path.join(root, os.path.expanduser(cat["folder"]))
        return root

    def ended(self, task):
        dl = task.dl
        with self.lock:
            if self.tasks.get(dl.id) is task:
                del self.tasks[dl.id]
        if dl.status == DONE:
            if self.settings["scan_command"]:
                self._scan(dl)
            self.listener("done", dl)
        elif dl.status == ERROR:
            self.listener("error", dl)

    def _scan(self, dl):
        import shlex
        try:
            args = shlex.split(self.settings["scan_command"])
            args = [a.replace("{file}", dl.path) for a in args] if "{file}" in \
                self.settings["scan_command"] else args + [dl.path]
            code = subprocess.run(args, capture_output=True, timeout=1800).returncode
            dl.note = "Virus scan: clean" if code == 0 else f"Virus scan reported a problem (code {code})"
        except (OSError, ValueError, subprocess.TimeoutExpired) as e:
            dl.note = f"Virus scan could not run: {e}"
        self.save(dl)

    # -- downloads ----------------------------------------------------------------------------
    def add(self, url, start=True, **options):
        dl = Download(url=normalize_url(url), added=time.time(), **options)
        if dl.filename:
            dl.filename = naming.safe_name(dl.filename)
        if "connections" not in options:
            dl.connections = self.settings["connections"]
        if dl.queue not in [q["name"] for q in self.queues]:
            dl.queue = self.queues[0]["name"]
        dl.status = QUEUED
        with self.lock:
            dl.id = max(self.items, default=0) + 1
            dl.order = time.time()
            self.items[dl.id] = dl
            self.save(dl)
        if start:
            self.start(dl.id)
        return dl

    def find(self, url):
        url = normalize_url(url)
        with self.lock:
            return next((d for d in self.items.values() if d.url == url), None)

    def start(self, id):
        with self.lock:
            dl = self.items.get(id)
            if dl is None or id in self.tasks or dl.status == DONE or self._quit.is_set():
                return
            self.tasks[id] = task = (MediaTask if dl.kind == "media" else Task)(dl, self)
            task.start()

    def pause(self, id):
        with self.lock:
            task, dl = self.tasks.get(id), self.items.get(id)
        if task:
            task.stop()
        elif dl and dl.status == QUEUED:
            dl.status = PAUSED
            self.save(dl)

    def enqueue(self, id, queue=None):
        dl = self.items[id]
        if queue:
            dl.queue = queue
        if id not in self.tasks and dl.status != DONE:
            dl.status, dl.error, dl.order = QUEUED, "", time.time()
        self.save(dl)

    def restart(self, id):
        """Throw away partial data and download again."""
        self._halt(id)
        dl = self.items[id]
        self._drop_part(dl)
        dl.segments, dl.received, dl.total, dl.resumable, dl.elapsed = [], 0, None, None, 0.0
        dl.path, dl.final_url, dl.status, dl.note = "", "", PAUSED, ""
        self.start(id)

    def refresh_url(self, id, url):
        """Point a download at a new address (an expired link) and keep its progress."""
        self._halt(id)
        dl = self.items[id]
        dl.url, dl.final_url = normalize_url(url), ""
        dl.etag = dl.modified = ""  # the new host may use other validators; size is still checked
        dl.error = ""
        if dl.status == ERROR:
            dl.status = PAUSED
        self.save(dl)

    def set_limit(self, id, limit):
        dl = self.items[id]
        dl.limit = limit
        task = self.tasks.get(id)
        if task:
            task.bucket.rate = limit
        self.save(dl)

    def move(self, id, delta):
        """Shift a waiting download earlier (-1) or later (+1) in its queue."""
        with self.lock:
            line = self.waiting(self.items[id].queue)
            at = next((i for i, d in enumerate(line) if d.id == id), None)
            if at is None or not 0 <= at + delta < len(line):
                return
            a, b = line[at], line[at + delta]
            a.order, b.order = b.order, a.order
            self.save(a)
            self.save(b)

    def remove(self, id, delete_file=False):
        self._halt(id)
        with self.lock:
            dl = self.items.pop(id, None)
            self.db.execute("DELETE FROM downloads WHERE id=?", (id,))
        if dl:
            self._drop_part(dl)
            if delete_file and dl.path and os.path.isfile(dl.path):
                os.unlink(dl.path)

    def _halt(self, id):
        task = self.tasks.get(id)
        if task:
            task.stop()
            task.join(12)

    @staticmethod
    def _drop_part(dl):
        if dl.part and os.path.basename(dl.part).startswith(".sluice-"):
            try:
                os.unlink(dl.part)
            except OSError:
                pass
        dl.part = ""

    def snapshot(self):
        with self.lock:
            return list(self.items.values()), dict(self.tasks)

    # -- queues -------------------------------------------------------------------------------
    def queue(self, name):
        return next((q for q in self.queues if q["name"] == name), None)

    def waiting(self, name):
        with self.lock:
            return sorted((d for d in self.items.values() if d.queue == name and d.status == QUEUED
                           and d.id not in self.tasks), key=lambda d: d.order)

    def start_queue(self, name):
        q = self.queue(name)
        q["running"], q["worked"] = True, False
        self.save_queues()

    def stop_queue(self, name):
        q = self.queue(name)
        q["running"] = False
        self.save_queues()
        for id, task in self.snapshot()[1].items():
            if task.dl.queue == name:
                task.stop()
                task.join(12)
                if task.dl.status == PAUSED:
                    self.enqueue(id)

    def _tick_loop(self):
        while not self._quit.wait(0.4):
            try:
                self.tick()
            except Exception:
                import traceback
                traceback.print_exc()

    def tick(self, now=None):
        now = now or datetime.now()
        minute = now.strftime("%Y-%m-%d %H:%M")
        if minute != self._last_minute:
            self._last_minute = minute
            for q in list(self.queues):
                if not q["scheduled"]:
                    continue
                if q["start"] == minute[-5:] and now.weekday() in q["days"] and not q["running"]:
                    self.start_queue(q["name"])
                elif q["stop"] and q["stop"] == minute[-5:] and q["running"]:
                    self.stop_queue(q["name"])
        for q in list(self.queues):
            if not q["running"]:
                continue
            line = self.waiting(q["name"])
            active = [t for t in self.snapshot()[1].values() if t.dl.queue == q["name"]]
            for dl in line[:max(0, q["concurrent"] - len(active))]:
                q["worked"] = True
                self.start(dl.id)
            if not line and not active:
                q["running"] = False
                self.save_queues()
                if q.get("worked"):
                    self.listener("queue_finished", q)

    def close(self):
        self._quit.set()
        tasks = self.snapshot()[1]
        for task in tasks.values():
            task.stop()
        for id, task in tasks.items():
            task.join(12)
            # leave it marked active so it resumes on the next start
            if task.dl.status == PAUSED and self.settings["resume_on_start"]:
                task.dl.status = ACTIVE
                self.save(task.dl)
        self._ticker.join(2)
        self.db.close()

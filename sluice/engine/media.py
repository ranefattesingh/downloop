"""Streaming video and audio through the yt-dlp program (HLS, DASH and supported sites)."""
from __future__ import annotations

import json
import os
import shutil
import signal
import subprocess
import threading
import time
from collections import deque

from .task import ACTIVE, DONE, ERROR, PAUSED, Bucket, Fatal, Stopped


def available():
    return shutil.which("yt-dlp")


def _common(net):
    args = [available() or "yt-dlp", "--ignore-config", "--no-playlist", "--no-warnings"]
    if net.proxy_mode == "manual" and net.proxy_url:
        args += ["--proxy", net.proxy_url]
    elif net.proxy_mode == "none":
        args += ["--proxy", ""]
    return args


def list_formats(url, net, referer=""):
    """Returns {title, duration, formats: [{id, label, size}]}, best first."""
    if not available():
        raise Fatal("Video downloads need yt-dlp. Install it and try again.")
    cmd = _common(net) + ["-J"] + (["--referer", referer] if referer else []) + ["--", url]
    try:
        run = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
    except subprocess.TimeoutExpired as e:
        raise Fatal("The page took too long to answer") from e
    if run.returncode:
        lines = run.stderr.strip().splitlines() or ["No video was found"]
        raise Fatal(lines[-1].removeprefix("ERROR: "))
    info = json.loads(run.stdout)
    if info.get("entries"):
        info = info["entries"][0]
    duration = info.get("duration") or 0

    def size(f):
        return f.get("filesize") or f.get("filesize_approx") or int((f.get("tbr") or 0) * 125 * duration)

    fmts = [f for f in info.get("formats") or [] if f.get("ext") != "mhtml"]
    audio = [f for f in fmts if f.get("vcodec") == "none" and f.get("acodec") != "none"]
    best_audio = max(audio, key=lambda f: f.get("abr") or f.get("tbr") or 0, default=None)
    rows, seen = [], set()
    for f in sorted(fmts, key=lambda f: (f.get("height") or 0, f.get("tbr") or 0), reverse=True):
        if f.get("vcodec") == "none":
            continue
        silent = f.get("acodec") == "none" and best_audio is not None
        key = (f.get("height"), f.get("ext"), f.get("fps"))
        if f.get("height") and key in seen:
            continue
        seen.add(key)
        fps = f.get("fps") or 0
        name = f"{f['height']}p" if f.get("height") else f.get("format_note") or f["format_id"]
        label = f"{name}{f' {fps:.0f}fps' if fps > 30 else ''} · {f.get('ext', '')}"
        rows.append({"id": f"{f['format_id']}+{best_audio['format_id']}" if silent else f["format_id"],
                     "label": label, "size": size(f) + (size(best_audio) if silent else 0)})
    for f in sorted(audio, key=lambda f: f.get("abr") or f.get("tbr") or 0, reverse=True)[:4]:
        rate = f.get("abr") or f.get("tbr") or 0
        rows.append({"id": f["format_id"], "size": size(f),
                     "label": f"Audio only{f' {rate:.0f} kbps' if rate else ''} · {f.get('ext', '')}"})
    return {"title": info.get("title") or "video", "duration": duration,
            "formats": rows or [{"id": "best", "label": "Best available", "size": 0}]}


class MediaTask:
    """Same surface as Task, but the transfer is done by a yt-dlp process."""

    def __init__(self, dl, env):
        self.dl, self.env = dl, env
        self.stop_event = threading.Event()
        self.bucket = Bucket(dl.limit)
        self.proc = None
        self.speed = 0.0
        self.workers = 0
        self.thread = threading.Thread(target=self._run, daemon=True, name=f"media-{dl.id}")

    def start(self):
        self.dl.status, self.dl.phase, self.dl.error = ACTIVE, "Reading page", ""
        self.thread.start()

    def stop(self):
        self.stop_event.set()
        if self.proc and self.proc.poll() is None:
            try:
                os.killpg(self.proc.pid, signal.SIGTERM)
            except ProcessLookupError:
                pass

    def join(self, timeout=None):
        if self.thread.ident:
            self.thread.join(timeout)

    def lanes(self):
        d = self.dl
        return [(0, d.received, d.total, True)] if d.total else []

    def _command(self):
        dl, net = self.dl, self.env.net
        name = "%(title).180B.%(ext)s"
        if dl.filename:
            name = os.path.splitext(dl.filename)[0].replace("%", "%%") + ".%(ext)s"
        progress = ('{"got":%(progress.downloaded_bytes|0)d,"total":%(progress.total_bytes|0)d,'
                    '"about":%(progress.total_bytes_estimate|0)d,"speed":%(progress.speed|0)d}')
        cmd = _common(net) + [
            "--newline", "--progress", "--no-simulate", "--continue", "--no-mtime",
            "--progress-template", "download:SLUICE " + progress,
            "--print", "after_move:SLUICEFILE %(filepath)s",
            "-N", str(max(1, min(16, dl.connections))),
            "-f", dl.media_format or "bv*+ba/b",
            "-P", dl.folder, "-o", name]
        rate = min((r for r in (dl.limit, self.env.bucket.rate) if r > 0), default=0)
        if rate:
            cmd += ["-r", str(rate)]
        if dl.referer:
            cmd += ["--referer", dl.referer]
        if dl.user_agent:
            cmd += ["--user-agent", dl.user_agent]
        return cmd + ["--", dl.url]

    def _run(self):
        dl, began, before = self.dl, time.monotonic(), self.dl.elapsed
        try:
            if not available():
                raise Fatal("Video downloads need yt-dlp. Install it and try again.")
            self.env.place(dl)
            os.makedirs(dl.folder, exist_ok=True)
            self._watch(before, began)
            dl.status, dl.phase, dl.finished = DONE, "", time.time()
        except Stopped:
            dl.status, dl.phase = PAUSED, ""
        except Exception as e:
            dl.status, dl.phase, dl.error = ERROR, "", str(e) or type(e).__name__
        finally:
            dl.elapsed = before + time.monotonic() - began
            self.speed = 0.0
            self.env.save(dl)
            self.env.ended(self)

    def _watch(self, before, began):
        dl, tail, path, base, last = self.dl, deque(maxlen=30), "", 0, 0
        self.proc = subprocess.Popen(self._command(), stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                     stdin=subprocess.DEVNULL, text=True, errors="replace",
                                     start_new_session=True)
        if self.stop_event.is_set():
            self.stop()
        for line in self.proc.stdout:
            line = line.strip()
            if line.startswith("SLUICEFILE "):
                path = line[11:]
            elif line.startswith("SLUICE "):
                try:
                    p = json.loads(line[7:])
                except ValueError:
                    continue
                if p["got"] < last:  # the next stream (audio after video) began
                    base += last
                last = p["got"]
                size = p["total"] or p["about"]
                dl.phase, self.speed, self.workers = "Downloading", p["speed"], 1
                dl.received = base + last
                dl.total = base + size if size else None
                dl.elapsed = before + time.monotonic() - began
            elif line:
                tail.append(line)
        code = self.proc.wait()
        if self.stop_event.is_set():
            raise Stopped
        if code or not path or not os.path.exists(path):
            errors = [t for t in tail if t.startswith("ERROR")] or list(tail) or ["yt-dlp failed"]
            raise Fatal(errors[-1].removeprefix("ERROR: "))
        dl.path, dl.filename = path, os.path.basename(path)
        dl.received = dl.total = os.path.getsize(path)

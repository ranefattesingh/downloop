"""Site grabber: walk pages from a start address and list the files they link to."""
from __future__ import annotations

import os
import re
import urllib.robotparser
from collections import deque
from html.parser import HTMLParser
from urllib.parse import urldefrag, urljoin, urlsplit

from .naming import guess_name
from .net import NetError, normalize_url, open_url

PAGE_EXTS = {"", "html", "htm", "php", "asp", "aspx", "jsp", "xhtml", "shtml", "cgi"}


class _Links(HTMLParser):
    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.base, self.links, self.assets = "", [], []

    def handle_starttag(self, tag, attrs):
        a = {k: v for k, v in attrs if v}
        if tag == "base" and "href" in a:
            self.base = a["href"]
        elif tag in ("a", "area") and "href" in a:
            self.links.append(a["href"])
        elif tag in ("img", "source", "video", "audio", "embed", "track"):
            if "src" in a:
                self.assets.append(a["src"])
            for part in a.get("srcset", "").split(","):
                if part.strip():
                    self.assets.append(part.split()[0])


def _ext(url):
    return os.path.splitext(urlsplit(url).path)[1].lstrip(".").lower()


def crawl(net, start, depth=1, exts=(), same_host=True, max_pages=200, stop=None, on_file=None,
          on_page=None, include="", exclude=""):
    """Yields nothing; reports through callbacks. Returns the file links found, in order."""
    start = normalize_url(start)
    host = urlsplit(start).hostname
    wanted = {e.lower().lstrip(".") for e in exts}
    inc = re.compile(include) if include else None
    exc = re.compile(exclude) if exclude else None
    robots, files, seen = {}, {}, {start}
    todo, pages = deque([(start, 0)]), 0

    def allowed(url):
        p = urlsplit(url)
        root = f"{p.scheme}://{p.netloc}"
        if root not in robots:
            rp = urllib.robotparser.RobotFileParser()
            try:
                resp = open_url(net, root + "/robots.txt")
                rp.parse(resp.read(200_000).decode("utf-8", "replace").splitlines())
                resp.close()
            except (NetError, ValueError):
                rp.allow_all = True
            robots[root] = rp
        return robots[root].can_fetch("Sluice", url)

    def add_file(url, page):
        if url in files or (inc and not inc.search(url)) or (exc and exc.search(url)):
            return
        files[url] = page
        if on_file:
            on_file(url, page)

    while todo and pages < max_pages and not (stop and stop.is_set()):
        page, level = todo.popleft()
        if not allowed(page):
            continue
        if on_page:
            on_page(page, pages, len(todo))
        try:
            resp = open_url(net, page)
        except (NetError, ValueError):
            continue
        try:
            pages += 1
            if "html" not in resp.headers.get("content-type", ""):
                if not wanted or _ext(guess_name(resp.url, resp.headers)) in wanted:
                    add_file(page, page)
                continue
            body = b""
            while len(body) < 4_000_000 and (part := resp.read()):
                body += part
        except OSError:
            continue
        finally:
            resp.close()
        parser = _Links()
        parser.feed(body.decode("utf-8", "replace"))
        base = urljoin(resp.url, parser.base)
        for raw, asset in [(u, False) for u in parser.links] + [(u, True) for u in parser.assets]:
            try:
                url = normalize_url(urldefrag(urljoin(base, raw))[0])
            except ValueError:
                continue
            ext = _ext(url)
            if ext in wanted or (not wanted and (asset or ext not in PAGE_EXTS)):
                add_file(url, page)
            elif not asset and ext in PAGE_EXTS and level < depth and url not in seen \
                    and (not same_host or urlsplit(url).hostname == host):
                seen.add(url)
                todo.append((url, level + 1))
    return list(files)

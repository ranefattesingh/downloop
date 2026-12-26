"""File names, categories and batch patterns."""
from __future__ import annotations

import mimetypes
import os
import re
from email.message import Message
from urllib.parse import unquote, urlsplit

DEFAULT_CATEGORIES = [
    {"name": "Archives", "folder": "Archives", "exts": "zip rar 7z tar gz tgz bz2 xz zst iso img lz4 cab"},
    {"name": "Documents", "folder": "Documents", "exts": "pdf doc docx odt rtf txt epub mobi xls xlsx ods ppt pptx odp csv md"},
    {"name": "Music", "folder": "Music", "exts": "mp3 flac ogg opus wav m4a aac wma aiff"},
    {"name": "Programs", "folder": "Programs", "exts": "exe msi deb rpm appimage dmg pkg apk jar run flatpakref bin sh"},
    {"name": "Video", "folder": "Video", "exts": "mp4 mkv webm avi mov wmv flv mpg mpeg m4v ts 3gp ogv"},
    {"name": "Pictures", "folder": "Pictures", "exts": "jpg jpeg png gif webp svg bmp tif tiff avif heic psd"},
]


def safe_name(name, fallback="download"):
    name = name.replace("\\", "/").rsplit("/", 1)[-1]
    name = re.sub(r'[\x00-\x1f\x7f<>:"|?*]', "_", name).strip().strip(".").strip()
    if not name:
        return fallback
    while len(name.encode()) > 200:
        stem, ext = os.path.splitext(name)
        name = stem[:-1] + ext if stem and len(ext) < 40 else name[:-1]
    return name


def from_disposition(value):
    if not value:
        return ""
    try:  # headers arrive as latin-1; many servers put raw UTF-8 there
        value = value.encode("latin-1").decode("utf-8")
    except UnicodeError:
        pass
    m = re.search(r"filename\*\s*=\s*([\w-]+)'[^']*'([^;]+)", value, re.I)
    if m:
        try:
            return unquote(m[2].strip().strip('"'), encoding=m[1])
        except LookupError:
            pass
    msg = Message()
    msg["content-disposition"] = value
    return unquote(msg.get_filename() or "")


def guess_name(url, headers=None):
    headers = headers or {}
    name = from_disposition(headers.get("content-disposition"))
    if not name:
        parts = urlsplit(url)
        name = unquote(parts.path.rstrip("/").rsplit("/", 1)[-1]) or parts.hostname or "download"
        ctype = headers.get("content-type", "").split(";")[0].strip().lower()
        known = mimetypes.guess_type(name)[0] or re.search(r"\.[A-Za-z0-9]{2,5}$", name)
        if ctype and ctype != "application/octet-stream" and (
                not known or not parts.path.strip("/")):
            name += mimetypes.guess_extension(ctype) or ""
    return safe_name(name)


def categorize(name, categories):
    ext = os.path.splitext(name)[1].lstrip(".").lower()
    for cat in categories:
        if ext and ext in cat["exts"].lower().replace(",", " ").split():
            return cat["name"]
    return "Other"


def unique_path(path):
    if not os.path.lexists(path):
        return path
    stem, ext = os.path.splitext(path)
    if stem.endswith(".tar"):
        stem, ext = stem[:-4], ".tar" + ext
    n = 1
    while os.path.lexists(f"{stem} ({n}){ext}"):
        n += 1
    return f"{stem} ({n}){ext}"


def expand_pattern(url, limit=5000):
    """'a[01-03].jpg' -> a01, a02, a03; '[a-e]' works too. Several groups multiply."""
    m = re.search(r"\[(\d+)-(\d+)\]|\[([a-z])-([a-z])\]|\[([A-Z])-([A-Z])\]", url)
    if not m:
        return [url]
    if m[1] is not None:
        lo, hi = int(m[1]), int(m[2])
        width = len(m[1]) if m[1].startswith("0") else 0
        if abs(hi - lo) >= limit:
            raise ValueError(f"That pattern makes more than {limit} links")
        items = [str(i).zfill(width) for i in range(lo, hi + 1)]
    else:
        a, b = (m[3], m[4]) if m[3] else (m[5], m[6])
        items = [chr(c) for c in range(ord(a), ord(b) + 1)]
    if not items:
        raise ValueError("The range in the pattern runs backwards")
    out = []
    for item in items:
        out += expand_pattern(url[:m.start()] + item + url[m.end():], limit)
        if len(out) > limit:
            raise ValueError(f"That pattern makes more than {limit} links")
    return out


def find_links(text):
    seen = dict.fromkeys(u.rstrip(".,;)>]") for u in
                         re.findall(r"(?:https?|ftps?)://[^\s\"'<>]+", text))
    return list(seen)

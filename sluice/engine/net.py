"""HTTP(S) and FTP(S) opening, behind one small streaming response interface."""
from __future__ import annotations

import base64
import ftplib
import http.client
import re
import socket
import ssl
import struct
import urllib.request
from dataclasses import dataclass, field
from urllib.parse import quote, unquote, urljoin, urlsplit, urlunsplit

DEFAULT_UA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Sluice/1.0"
SCHEMES = ("http", "https", "ftp", "ftps")
REDIRECTS = (301, 302, 303, 307, 308)


class NetError(Exception):
    """A connection-level problem; usually worth retrying."""


class HttpError(NetError):
    def __init__(self, status, reason="", retry_after=0):
        super().__init__(f"Server answered {status} {reason}".strip())
        self.status = status
        self.retry_after = retry_after


@dataclass
class NetConfig:
    proxy_mode: str = "system"  # none | system | manual
    proxy_url: str = ""
    user_agent: str = DEFAULT_UA
    timeout: float = 30.0
    logins: list = field(default_factory=list)  # [{host, user, password}]

    def proxy_for(self, scheme, host):
        if self.proxy_mode == "manual":
            return self.proxy_url or None
        if self.proxy_mode == "system":
            if urllib.request.proxy_bypass(host):
                return None
            proxies = urllib.request.getproxies()
            return proxies.get(scheme) or proxies.get("all")
        return None

    def login_for(self, host):
        for entry in self.logins:
            want = entry.get("host", "").lower().strip()
            if want and (host == want or host.endswith("." + want)):
                return entry.get("user", ""), entry.get("password", "")
        return None


def normalize_url(url):
    """Trim, default the scheme and percent-encode; raises ValueError when unusable."""
    url = url.strip()
    if "://" not in url:
        url = "https://" + url
    parts = urlsplit(url)
    if parts.scheme.lower() not in SCHEMES:
        raise ValueError(f"Unsupported link type: {parts.scheme}")
    if not parts.hostname:
        raise ValueError("The link has no host name")
    parts.port  # raises ValueError when malformed
    return urlunsplit((parts.scheme.lower(), parts.netloc,
                       quote(parts.path or "/", safe="%/:=&~+!$,;'@()*[]"),
                       quote(parts.query, safe="%/:=&?~+!$,;'@()*[]"), ""))


class Response:
    """A streaming body. `abort` is safe from another thread and wakes a blocked read."""

    def __init__(self, status, headers, url, reader, sock, closers):
        self.status = status
        self.headers = {k.lower(): v for k, v in headers.items()}
        self.url = url
        self._reader = reader
        self._sock = sock
        self._closers = closers

    def read(self, n=65536):
        return self._reader(n)

    def abort(self):
        try:
            self._sock.shutdown(socket.SHUT_RDWR)
        except (OSError, ValueError):
            pass

    def close(self):
        self.abort()
        for close in self._closers:
            try:
                close()
            except Exception:
                pass


def _recv_exact(sock, n):
    data = b""
    while len(data) < n:
        part = sock.recv(n - len(data))
        if not part:
            raise NetError("The proxy closed the connection")
        data += part
    return data


def _socks5(sock, host, port, user, password):
    sock.sendall(b"\x05\x02\x00\x02" if user else b"\x05\x01\x00")
    method = _recv_exact(sock, 2)[1]
    if method == 2 and user:
        u, p = user.encode(), (password or "").encode()
        sock.sendall(b"\x01" + bytes([len(u)]) + u + bytes([len(p)]) + p)
        if _recv_exact(sock, 2)[1] != 0:
            raise NetError("The SOCKS proxy rejected the login")
    elif method != 0:
        raise NetError("The SOCKS proxy requires a login")
    name = host.encode("idna")
    sock.sendall(b"\x05\x01\x00\x03" + bytes([len(name)]) + name + struct.pack(">H", port))
    reply = _recv_exact(sock, 4)
    if reply[1] != 0:
        raise NetError(f"The SOCKS proxy could not connect (code {reply[1]})")
    size = {1: 4, 4: 16}.get(reply[3]) or _recv_exact(sock, 1)[0]
    _recv_exact(sock, size + 2)


def _basic(user, password):
    return "Basic " + base64.b64encode(f"{user}:{password or ''}".encode()).decode()


def _connect(cfg, scheme, host, port):
    """Returns (socket, http_proxy_headers or None). Tunnels unless plain HTTP over an HTTP proxy."""
    proxy = cfg.proxy_for(scheme, host)
    if not proxy:
        return socket.create_connection((host, port), cfg.timeout), None
    p = urlsplit(proxy if "://" in proxy else "http://" + proxy)
    socks = p.scheme.startswith("socks")
    user = unquote(p.username) if p.username else None
    password = unquote(p.password) if p.password else None
    sock = socket.create_connection((p.hostname, p.port or (1080 if socks else 8080)), cfg.timeout)
    try:
        if socks:
            _socks5(sock, host, port, user, password)
            return sock, None
        auth = {"Proxy-Authorization": _basic(user, password)} if user else {}
        if scheme == "http":
            return sock, auth
        head = f"CONNECT {host}:{port} HTTP/1.1\r\nHost: {host}:{port}\r\n"
        head += "".join(f"{k}: {v}\r\n" for k, v in auth.items())
        sock.sendall(head.encode() + b"\r\n")
        reply = b""
        while not reply.endswith(b"\r\n\r\n"):
            reply += _recv_exact(sock, 1)
            if len(reply) > 65536:
                raise NetError("The proxy sent an invalid answer")
        if reply.split(None, 2)[1] != b"200":
            raise NetError("The proxy refused the connection: "
                           + reply.split(b"\r\n")[0].decode("latin-1"))
        return sock, None
    except BaseException:
        sock.close()
        raise


_tls = None


def tls_context():
    global _tls
    if _tls is None:
        _tls = ssl.create_default_context()
    return _tls


def _http_once(cfg, url, headers, method, on_socket):
    parts = urlsplit(url)
    host = parts.hostname
    port = parts.port or (443 if parts.scheme == "https" else 80)
    sock, proxy_headers = _connect(cfg, parts.scheme, host, port)
    try:
        sock.settimeout(cfg.timeout)
        if parts.scheme == "https":
            sock = tls_context().wrap_socket(sock, server_hostname=host)
        if on_socket:
            on_socket(sock)
        conn = http.client.HTTPConnection(host, port, timeout=cfg.timeout)
        conn.sock = sock
        target = urlunsplit(("", "", parts.path or "/", parts.query, ""))
        if proxy_headers is not None:
            target = f"http://{parts.netloc.rsplit('@', 1)[-1]}{target}"
            headers = {**headers, **proxy_headers}
        headers = {**headers, "Host": parts.netloc.rsplit("@", 1)[-1].encode("idna").decode()
                   if not host.isascii() else parts.netloc.rsplit("@", 1)[-1]}
        conn.request(method, target, headers=headers)
        raw = conn.getresponse()
    except BaseException:
        sock.close()
        raise
    return Response(raw.status, dict(raw.getheaders()), url, raw.read1, sock,
                    [raw.close, conn.close, sock.close]), raw.reason


def _open_ftp(cfg, url, start, on_socket):
    parts = urlsplit(url)
    login = cfg.login_for(parts.hostname)
    user = unquote(parts.username or "") or (login[0] if login else "anonymous")
    password = unquote(parts.password or "") or (login[1] if login else "sluice@")
    ftp = (ftplib.FTP_TLS if parts.scheme == "ftps" else ftplib.FTP)(timeout=cfg.timeout)
    try:
        ftp.connect(parts.hostname, parts.port or 21)
        if on_socket:
            on_socket(ftp.sock)
        ftp.login(user, password)
        if parts.scheme == "ftps":
            ftp.prot_p()
        path = unquote(parts.path)
        if "\r" in path or "\n" in path:
            raise NetError("Invalid FTP path")
        ftp.voidcmd("TYPE I")
        headers = {}
        try:
            size = ftp.size(path)
        except ftplib.error_perm:
            size = None
        try:
            headers["Last-Modified"] = ftp.sendcmd("MDTM " + path)[4:].strip()
        except ftplib.error_perm:
            pass
        ranged = size is not None
        if ranged:
            try:
                ftp.sendcmd(f"REST {start}")
            except ftplib.error_perm:
                ranged = False
        data = ftp.transfercmd("RETR " + path)
        data.settimeout(cfg.timeout)
        if ranged:
            headers["Content-Range"] = f"bytes {start}-{size - 1}/{size}"
        elif size is not None:
            headers["Content-Length"] = str(size)
        return Response(206 if ranged else 200, headers, url, data.recv, data,
                        [data.close, ftp.close])
    except ftplib.error_perm as e:
        ftp.close()
        raise HttpError(401 if str(e)[:3] == "530" else 404, str(e)[4:]) from e
    except BaseException:
        ftp.close()
        raise


def open_url(cfg, url, headers=None, rng=None, if_range=None, method="GET", on_socket=None,
             login=None, origin=None):
    """Open `url`, following redirects. `rng` is (start, end-exclusive or None).

    Cookies and credentials only go to the host of `origin` (default: `url`), so neither a redirect
    nor a remembered redirect target on another host, or on plain HTTP, ever receives them.
    """
    origin = urlsplit(origin or url)
    extra = {k: v for k, v in (headers or {}).items() if v}
    for _ in range(12):
        parts = urlsplit(url)
        if parts.scheme in ("ftp", "ftps"):
            try:
                return _open_ftp(cfg, url, rng[0] if rng else 0, on_socket)
            except (ftplib.Error, EOFError) as e:
                raise NetError(f"FTP: {e}") from e
        send = {"User-Agent": cfg.user_agent, "Accept": "*/*", "Accept-Encoding": "identity",
                "Connection": "close", **extra}
        trusted = parts.hostname == origin.hostname and (
            parts.scheme == "https" or origin.scheme == "http")
        if not trusted:
            send = {k: v for k, v in send.items() if k.lower() not in ("cookie", "authorization")}
        cred = None
        if parts.username:
            cred = unquote(parts.username), unquote(parts.password or "")
        elif login and trusted:
            cred = login
        else:
            cred = cfg.login_for(parts.hostname)
        if cred and "Authorization" not in send:
            send["Authorization"] = _basic(*cred)
        if rng:
            send["Range"] = f"bytes={rng[0]}-{'' if rng[1] is None else rng[1] - 1}"
            if if_range:
                send["If-Range"] = if_range
        try:
            resp, reason = _http_once(cfg, url, send, method, on_socket)
        except ssl.SSLCertVerificationError as e:
            raise NetError(f"The site's security certificate is not valid: {e.verify_message}") from e
        except socket.gaierror as e:
            raise NetError(f"Could not find the server {parts.hostname}") from e
        except TimeoutError as e:
            raise NetError("The connection timed out") from e
        except (OSError, http.client.HTTPException, UnicodeError) as e:
            raise NetError(f"Connection failed: {e or type(e).__name__}") from e
        if resp.status in REDIRECTS and "location" in resp.headers:
            resp.close()
            where = resp.headers["location"].encode("latin-1", "replace").decode("utf-8", "replace")
            url = normalize_url(urljoin(url, where))
            continue
        if resp.status not in (200, 206):
            resp.close()
            wait = resp.headers.get("retry-after", "")
            raise HttpError(resp.status, reason, int(wait) if wait.isdigit() else 0)
        return resp
    raise NetError("Too many redirects")


def parse_content_range(value):
    """'bytes 5-9/20' -> (5, 10, 20); total is None when the server does not know it."""
    m = re.match(r"\s*bytes\s+(\d+)-(\d+)/(\d+|\*)", value or "", re.I)
    if not m:
        return None
    return int(m[1]), int(m[2]) + 1, None if m[3] == "*" else int(m[3])

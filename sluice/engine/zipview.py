"""List a remote ZIP's contents by reading only its directory."""
import io
import zipfile

from .net import NetError, open_url, parse_content_range


class RemoteFile(io.RawIOBase):
    def __init__(self, net, url, headers=None, login=None):
        self.net, self.url, self.headers, self.login = net, url, headers, login
        resp = open_url(net, url, headers, (0, 1), login=login)
        rng = parse_content_range(resp.headers.get("content-range"))
        resp.close()
        if resp.status != 206 or not rng or rng[2] is None:
            raise NetError("The server does not allow reading parts of this file")
        self.size, self.pos = rng[2], 0

    def readable(self):
        return True

    def seekable(self):
        return True

    def tell(self):
        return self.pos

    def seek(self, offset, whence=0):
        self.pos = max(0, offset + (0, self.pos, self.size)[whence])
        return self.pos

    def readinto(self, buf):
        end = min(self.size, self.pos + len(buf))
        if end <= self.pos:
            return 0
        resp = open_url(self.net, self.url, self.headers, (self.pos, end), login=self.login)
        try:
            if resp.status != 206:
                raise NetError("The server ignored the requested range")
            n = 0
            while n < end - self.pos and (part := resp.read(min(65536, end - self.pos - n))):
                buf[n:n + len(part)] = part
                n += len(part)
        finally:
            resp.close()
        self.pos += n
        return n


def list_zip(net, url, headers=None, login=None):
    with zipfile.ZipFile(io.BufferedReader(RemoteFile(net, url, headers, login), 65536)) as z:
        return [(i.filename, i.file_size, i.compress_size) for i in z.infolist() if not i.is_dir()]

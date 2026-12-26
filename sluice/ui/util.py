import threading

from PySide6.QtCore import QObject, Qt, Signal
from PySide6.QtWidgets import QLabel, QPushButton


def size_text(n):
    if n is None:
        return "Unknown size"
    n = float(n)
    for unit in ("B", "KB", "MB", "GB", "TB"):
        if n < 1000 or unit == "TB":
            return f"{n:.0f} {unit}" if unit == "B" or n >= 100 else f"{n:.1f} {unit}"
        n /= 1000


def time_text(s):
    s = int(s)
    if s < 60:
        return f"{s} s"
    if s < 3600:
        return f"{s // 60} min {s % 60:02d} s"
    if s < 86400 * 2:
        return f"{s // 3600} h {s % 3600 // 60:02d} min"
    return f"{s // 86400} days"


def label(text="", muted=False, bad=False, wrap=True):
    w = QLabel(text)
    w.setTextFormat(Qt.PlainText)
    w.setWordWrap(wrap)
    w.setProperty("muted", muted)
    w.setProperty("bad", bad)
    return w


def button(text, slot, primary=False):
    b = QPushButton(text)
    b.setProperty("primary", primary)
    b.setAutoDefault(primary)
    b.setDefault(primary)
    b.clicked.connect(lambda: slot())
    return b


class Job(QObject):
    """Run fn() off the UI thread; deliver its result back on it."""
    _done = Signal(object, object)
    _alive = set()

    def __init__(self, fn, ok, fail=None):
        super().__init__()
        self._ok, self._fail, self.cancelled = ok, fail, False
        self._done.connect(self._finish, Qt.QueuedConnection)
        Job._alive.add(self)

        def work():
            try:
                out = fn(), None
            except Exception as e:
                out = None, e
            self._done.emit(*out)
        threading.Thread(target=work, daemon=True).start()

    def _finish(self, value, error):
        Job._alive.discard(self)
        if self.cancelled:
            return
        if error is None:
            self._ok(value)
        elif self._fail:
            self._fail(str(error) or type(error).__name__)

import os
import threading
from pathlib import Path

from PySide6.QtCore import QObject, Qt, QTime, QTimer, Signal
from PySide6.QtWidgets import (QAbstractItemView, QApplication, QCheckBox, QComboBox, QDialog,
                               QFileDialog, QFormLayout, QHBoxLayout, QHeaderView, QLineEdit,
                               QListWidget, QListWidgetItem, QPlainTextEdit, QSpinBox, QTableWidget,
                               QTableWidgetItem, QTabWidget, QTimeEdit, QToolButton, QVBoxLayout,
                               QWidget)

from ..engine import media, naming
from ..engine.grabber import crawl
from ..engine.net import normalize_url, open_url, parse_content_range
from ..engine.manager import new_queue
from ..engine.zipview import list_zip
from .util import Job, button, label, size_text


class Dialog(QDialog):
    def __init__(self, parent, title, width=560):
        super().__init__(parent)
        self.setWindowTitle(title)
        self.setMinimumWidth(width)
        self.box = QVBoxLayout(self)
        self.box.setContentsMargins(20, 18, 20, 16)
        self.box.setSpacing(12)
        self.jobs = []

    def job(self, fn, ok, fail=None):
        for j in self.jobs:
            j.cancelled = True
        self.jobs = [Job(fn, ok, fail)]

    def done(self, code):
        for j in self.jobs:
            j.cancelled = True
        super().done(code)

    def buttons(self, *right, left=()):
        row = QHBoxLayout()
        for b in left:
            row.addWidget(b)
        row.addStretch()
        for b in right:
            row.addWidget(b)
        self.box.addLayout(row)


def form():
    f = QFormLayout()
    f.setSpacing(10)
    f.setLabelAlignment(Qt.AlignLeft)
    f.setFieldGrowthPolicy(QFormLayout.ExpandingFieldsGrow)
    return f


def folder_row(edit, parent):
    row = QHBoxLayout()
    row.addWidget(edit)

    def pick():
        path = QFileDialog.getExistingDirectory(parent, "Choose a folder", edit.text())
        if path:
            edit.setText(path)
            edit.textEdited.emit(path)
    row.addWidget(button("Browse…", pick))
    return row


def queue_combo(manager, current="Main"):
    c = QComboBox()
    c.addItems([q["name"] for q in manager.queues])
    c.setCurrentText(current)
    return c


class AddDialog(Dialog):
    def __init__(self, parent, manager, url="", referer="", cookies="", user_agent="", filename=""):
        super().__init__(parent, "Add download")
        self.m, self.cookies, self.user_agent = manager, cookies, user_agent
        self.folder_touched, self.name_touched, self.made = False, bool(filename), None
        f = form()
        self.url = QLineEdit(url, placeholderText="https://")
        self.name = QLineEdit(filename, placeholderText="Taken from the server")
        self.name.textEdited.connect(self._named)
        self.category = QComboBox()
        self.category.addItems([c["name"] for c in manager.settings["categories"]] + ["Other"])
        self.category.setCurrentText("Other")
        self.category.activated.connect(lambda: self._fill_folder(True))
        self.folder = QLineEdit(manager.folder_for("Other"))
        self.folder.textEdited.connect(lambda: setattr(self, "folder_touched", True))
        self.queue = queue_combo(manager)
        f.addRow("Link", self.url)
        f.addRow("Name", self.name)
        f.addRow("Category", self.category)
        f.addRow("Save in", folder_row(self.folder, self))
        f.addRow("Queue", self.queue)
        self.box.addLayout(f)
        self.info = label("", muted=True)
        self.box.addWidget(self.info)
        self.more = QToolButton(text="More options", checkable=True)
        self.box.addWidget(self.more)
        self.extra = QWidget()
        x = form()
        x.setContentsMargins(0, 0, 0, 0)
        self.extra.setLayout(x)
        self.conns = QSpinBox(minimum=1, maximum=32, value=manager.settings["connections"])
        self.limit = QSpinBox(maximum=10_000_000, suffix=" KB/s", specialValueText="No limit", singleStep=100)
        self.user = QLineEdit()
        self.password = QLineEdit(echoMode=QLineEdit.Password)
        self.referer = QLineEdit(referer)
        self.checksum = QLineEdit(placeholderText="MD5, SHA-1, SHA-256 or SHA-512")
        for text, w in (("Connections", self.conns), ("Speed limit", self.limit), ("User name", self.user),
                        ("Password", self.password), ("Referring page", self.referer),
                        ("Checksum", self.checksum)):
            x.addRow(text, w)
        self.extra.hide()
        self.more.toggled.connect(lambda on: (self.extra.setVisible(on), self.adjustSize()))
        self.box.addWidget(self.extra)
        self.go = button("Download now", lambda: self._add(True), primary=True)
        self.later = button("Add to queue", lambda: self._add(False))
        self.buttons(button("Cancel", self.reject), self.later, self.go)
        self.timer = QTimer(self, singleShot=True, interval=500)
        self.timer.timeout.connect(self._probe)
        self.url.textChanged.connect(self._changed)
        self._changed()

    def _changed(self):
        ok = bool(self.url.text().strip())
        self.go.setEnabled(ok)
        self.later.setEnabled(ok)
        self.timer.start()

    def _named(self):
        self.name_touched = True
        self._recategorize()

    def _recategorize(self):
        self.category.setCurrentText(naming.categorize(self.name.text(), self.m.settings["categories"]))
        self._fill_folder()

    def _fill_folder(self, force=False):
        if force or not self.folder_touched:
            self.folder.setText(self.m.folder_for(self.category.currentText()))

    def _probe(self):
        try:
            url = normalize_url(self.url.text())
        except ValueError as e:
            self.info.setText(str(e) if self.url.text().strip() else "")
            return
        self.info.setText("Checking the link…")
        headers = {"Referer": self.referer.text(), "Cookie": self.cookies, "User-Agent": self.user_agent}
        login = (self.user.text(), self.password.text()) if self.user.text() else None

        def check():
            resp = open_url(self.m.net, url, headers, (0, None), login=login)
            resp.close()
            rng = parse_content_range(resp.headers.get("content-range"))
            size = rng[2] if rng else resp.headers.get("content-length")
            return naming.guess_name(resp.url, resp.headers), size and int(size), bool(rng), \
                resp.headers.get("content-type", "")

        def ok(result):
            name, size, resumable, ctype = result
            if not self.name_touched:
                self.name.setText(name)
                self._recategorize()
            notes = [size_text(size), "can be paused and resumed" if resumable
                     else "cannot be resumed: this server only sends whole files"]
            if ctype.startswith("text/html"):
                notes.append("this link is a web page; for a video on it use New > Video from a page")
            if self.m.find(url):
                notes.append("already in your list")
            self.info.setText(" · ".join(notes))
        self.job(check, ok, lambda e: self.info.setText(e))

    def _add(self, start):
        try:
            self.made = self.m.add(
                self.url.text(), start=start, filename=self.name.text().strip(),
                folder=os.path.expanduser(self.folder.text().strip()) if self.name.text() or self.folder_touched else "",
                category=self.category.currentText() if self.name.text() else "",
                queue=self.queue.currentText(), connections=self.conns.value(),
                limit=self.limit.value() * 1000, user=self.user.text(), password=self.password.text(),
                referer=self.referer.text(), checksum=self.checksum.text().strip(),
                cookies=self.cookies, user_agent=self.user_agent)
        except ValueError as e:
            self.info.setText(str(e))
            return
        self.accept()


class LinkPicker(QWidget):
    """A checkable list of links with a type filter."""

    def __init__(self):
        super().__init__()
        box = QVBoxLayout(self)
        box.setContentsMargins(0, 0, 0, 0)
        row = QHBoxLayout()
        self.filter = QLineEdit(placeholderText="Show only links containing…")
        self.filter.textChanged.connect(self._filter)
        row.addWidget(self.filter)
        row.addWidget(button("Select shown", lambda: self._mark(Qt.Checked)))
        row.addWidget(button("Clear", lambda: self._mark(Qt.Unchecked)))
        box.addLayout(row)
        self.list = QListWidget()
        self.list.setTextElideMode(Qt.ElideMiddle)
        self.list.setMinimumHeight(220)
        box.addWidget(self.list)

    def add(self, url, checked=True):
        item = QListWidgetItem(url)
        item.setFlags(Qt.ItemIsUserCheckable | Qt.ItemIsEnabled | Qt.ItemIsSelectable)
        item.setCheckState(Qt.Checked if checked else Qt.Unchecked)
        self.list.addItem(item)

    def set(self, urls):
        self.list.clear()
        for u in urls:
            self.add(u)
        self._filter(self.filter.text())

    def _items(self):
        return [self.list.item(i) for i in range(self.list.count())]

    def _filter(self, text):
        for it in self._items():
            it.setHidden(text.lower() not in it.text().lower())

    def _mark(self, state):
        for it in self._items():
            if not it.isHidden():
                it.setCheckState(state)

    def chosen(self):
        return [it.text() for it in self._items() if it.checkState() == Qt.Checked and not it.isHidden()]


class ManyDialog(Dialog):
    """Base for dialogs that put many links into a queue."""

    def add_footer(self, manager, *left):
        self.m = manager
        row = QHBoxLayout()
        self.queue = queue_combo(manager)
        self.start = QCheckBox("Start the queue now", checked=True)
        row.addWidget(label("Queue", wrap=False))
        row.addWidget(self.queue)
        row.addWidget(self.start)
        row.addStretch()
        self.box.addLayout(row)
        self.go = button("Add downloads", self._add, primary=True)
        self.buttons(button("Cancel", self.reject), self.go, left=left)

    def options(self):
        return {}

    def _add(self):
        urls = self.picker.chosen()
        if not urls:
            self.status.setText("Select at least one link.")
            return
        for u in urls:
            try:
                self.m.add(u, start=False, queue=self.queue.currentText(), **self.options())
            except ValueError:
                pass
        if self.start.isChecked():
            self.m.start_queue(self.queue.currentText())
        self.accept()


class BatchDialog(ManyDialog):
    def __init__(self, parent, manager, text="", referer="", cookies="", user_agent=""):
        super().__init__(parent, "Add many links", 680)
        self.extra = {"referer": referer, "cookies": cookies, "user_agent": user_agent}
        self.box.addWidget(label("One link per line, or a pattern: photo[001-120].jpg makes 120 links and "
                                 "disc[a-d].iso makes four.", muted=True))
        self.text = QPlainTextEdit(text)
        self.text.setMaximumHeight(120)
        self.box.addWidget(self.text)
        self.picker = LinkPicker()
        self.box.addWidget(self.picker)
        self.status = label("", muted=True)
        self.box.addWidget(self.status)
        self.add_footer(manager, button("Open a list…", self._open))
        self.text.textChanged.connect(self._expand)
        self._expand()

    def options(self):
        return self.extra

    def _open(self):
        path, _ = QFileDialog.getOpenFileName(self, "Open a list of links", "", "Text files (*.txt *.html);;All files (*)")
        if path:
            self.text.setPlainText("\n".join(naming.find_links(Path(path).read_text(errors="replace"))))

    def _expand(self):
        urls = {}
        try:
            for line in self.text.toPlainText().splitlines():
                if line.strip():
                    for u in naming.expand_pattern(line.strip()):
                        urls[normalize_url(u)] = 1
            self.status.setText(f"{len(urls)} links" if urls else "")
        except ValueError as e:
            self.status.setText(str(e))
        self.picker.set(urls)


class GrabberDialog(ManyDialog):
    class Bridge(QObject):
        file = Signal(str)
        page = Signal(str, int, int)

    def __init__(self, parent, manager, url=""):
        super().__init__(parent, "Grab files from a site", 700)
        self.stopper, self.bridge = threading.Event(), self.Bridge()
        f = form()
        self.url = QLineEdit(url, placeholderText="https://")
        self.types = QLineEdit("pdf zip jpg png mp3 mp4", placeholderText="Empty = every file")
        self.depth = QSpinBox(maximum=5, value=1)
        self.same = QCheckBox("Stay on this site", checked=True)
        f.addRow("Start page", self.url)
        f.addRow("File types", self.types)
        f.addRow("Levels to follow", self.depth)
        f.addRow("", self.same)
        self.box.addLayout(f)
        self.scan = button("Look for files", self._scan)
        row = QHBoxLayout()
        row.addWidget(self.scan)
        self.status = label("Reads up to 200 pages and respects the site's robots.txt.", muted=True)
        row.addWidget(self.status, 1)
        self.box.addLayout(row)
        self.picker = LinkPicker()
        self.box.addWidget(self.picker)
        self.add_footer(manager)
        self.bridge.file.connect(lambda u: self.picker.add(u))
        self.bridge.page.connect(lambda u, n, left: self.status.setText(f"Page {n + 1}, {left} waiting: {u[:70]}"))

    def options(self):
        return {"referer": self.url.text()}

    def _scan(self):
        if self.scan.text() == "Stop":
            self.stopper.set()
            return
        try:
            url = normalize_url(self.url.text())
        except ValueError as e:
            self.status.setText(str(e))
            return
        self.stopper.clear()
        self.picker.list.clear()
        self.scan.setText("Stop")
        types, depth, same = self.types.text().replace(",", " ").split(), self.depth.value(), self.same.isChecked()

        def finish(text):
            self.scan.setText("Look for files")
            self.status.setText(text)
        self.job(lambda: crawl(self.m.net, url, depth, types, same, stop=self.stopper,
                               on_file=lambda u, p: self.bridge.file.emit(u), on_page=self.bridge.page.emit),
                 lambda files: finish(f"Found {len(files)} files"), finish)

    def done(self, code):
        self.stopper.set()
        super().done(code)


class MediaDialog(Dialog):
    def __init__(self, parent, manager, url="", referer=""):
        super().__init__(parent, "Video from a page")
        self.m, self.referer = manager, referer
        row = QHBoxLayout()
        self.url = QLineEdit(url, placeholderText="Page or stream link")
        self.look = button("Find video", self._look, primary=True)
        row.addWidget(self.url)
        row.addWidget(self.look)
        self.box.addLayout(row)
        self.status = label("" if media.available() else "This needs the yt-dlp program, which is not installed.", muted=True)
        self.box.addWidget(self.status)
        self.list = QListWidget()
        self.list.setMinimumHeight(200)
        self.box.addWidget(self.list)
        self.box.addWidget(label("Only download video you have the right to keep. Copy-protected (DRM) streams do not work.", muted=True))
        self.queue = queue_combo(manager)
        self.go = button("Download", lambda: self._add(True))
        self.later = button("Add to queue", lambda: self._add(False))
        self.buttons(self.queue, self.later, self.go)
        self.title = ""
        self._ready(False)
        if url:
            self._look()

    def _ready(self, on):
        self.go.setEnabled(on)
        self.later.setEnabled(on)

    def _look(self):
        try:
            url = normalize_url(self.url.text())
        except ValueError as e:
            self.status.setText(str(e))
            return
        self.list.clear()
        self._ready(False)
        self.status.setText("Reading the page…")
        self.job(lambda: media.list_formats(url, self.m.net, self.referer), self._show, self.status.setText)

    def _show(self, info):
        self.title = info["title"]
        self.status.setText(self.title)
        for f in info["formats"]:
            it = QListWidgetItem(f["label"] + (f"   about {size_text(f['size'])}" if f["size"] else ""))
            it.setData(Qt.UserRole, f["id"])
            self.list.addItem(it)
        self.list.setCurrentRow(0)
        self._ready(True)

    def _add(self, start):
        self.m.add(self.url.text(), start=start, kind="media", filename=self.title + ".mp4",
                   media_format=self.list.currentItem().data(Qt.UserRole), referer=self.referer,
                   queue=self.queue.currentText())
        self.accept()


class ZipDialog(Dialog):
    def __init__(self, parent, manager, dl):
        super().__init__(parent, "Look inside " + (dl.filename or "archive"))
        self.status = label("Reading the archive's index…", muted=True)
        self.box.addWidget(self.status)
        self.table = QTableWidget(0, 2)
        self.table.setHorizontalHeaderLabels(["File", "Size"])
        self.table.horizontalHeader().setSectionResizeMode(0, QHeaderView.Stretch)
        self.table.verticalHeader().hide()
        self.table.setEditTriggers(QAbstractItemView.NoEditTriggers)
        self.table.setMinimumHeight(260)
        self.box.addWidget(self.table)
        self.buttons(button("Close", self.reject, primary=True))
        headers = {"Referer": dl.referer, "Cookie": dl.cookies}
        self.job(lambda: list_zip(manager.net, dl.url, headers, (dl.user, dl.password) if dl.user else None),
                 self._show, lambda e: self.status.setText("Could not read it: " + e))

    def _show(self, rows):
        self.status.setText(f"{len(rows)} files, {size_text(sum(r[1] for r in rows))} unpacked")
        self.table.setRowCount(len(rows))
        for i, (name, size, _) in enumerate(rows):
            self.table.setItem(i, 0, QTableWidgetItem(name))
            self.table.setItem(i, 1, QTableWidgetItem(size_text(size)))


class RefreshDialog(Dialog):
    def __init__(self, parent, manager, dl):
        super().__init__(parent, "Refresh link")
        self.box.addWidget(label("When a link expires, copy a new one for the same file from the site and paste "
                                 "it here. What you already have is kept."))
        self.url = QLineEdit(dl.url)
        self.url.selectAll()
        self.box.addWidget(self.url)
        self.status = label("", bad=True)
        self.box.addWidget(self.status)

        def save():
            try:
                manager.refresh_url(dl.id, self.url.text())
            except ValueError as e:
                self.status.setText(str(e))
                return
            manager.start(dl.id)
            self.accept()
        self.buttons(button("Cancel", self.reject), button("Use link and resume", save, primary=True))


FINISH = [("none", "Do nothing"), ("quit", "Close Sluice"), ("suspend", "Suspend the computer"),
          ("shutdown", "Turn off the computer"), ("command", "Run a command")]


class QueueDialog(Dialog):
    def __init__(self, parent, manager, current="Main"):
        super().__init__(parent, "Queues and schedule", 720)
        self.m, self.row = manager, -1
        self.data = [dict(q) for q in manager.queues]
        self.names = {q["name"]: q["name"] for q in self.data}
        body = QHBoxLayout()
        left = QVBoxLayout()
        self.list = QListWidget()
        self.list.setMaximumWidth(170)
        left.addWidget(self.list)
        row = QHBoxLayout()
        row.addWidget(button("New", self._new))
        self.delete = button("Delete", self._delete)
        row.addWidget(self.delete)
        left.addLayout(row)
        body.addLayout(left)
        f = form()
        self.name = QLineEdit()
        self.conc = QSpinBox(minimum=1, maximum=20)
        self.sched = QCheckBox("Start by itself")
        self.start = QTimeEdit(displayFormat="HH:mm")
        self.stops = QCheckBox("Stop at")
        self.stop = QTimeEdit(displayFormat="HH:mm")
        self.days = [QCheckBox(d) for d in ("Mo", "Tu", "We", "Th", "Fr", "Sa", "Su")]
        days = QHBoxLayout()
        for d in self.days:
            days.addWidget(d)
        self.finish = QComboBox()
        for key, text in FINISH:
            self.finish.addItem(text, key)
        self.command = QLineEdit(placeholderText="Command to run")
        for text, w in (("Name", self.name), ("Downloads at once", self.conc), ("Schedule", self.sched),
                        ("Start at", self.start), (self.stops, self.stop), ("On days", days),
                        ("When finished", self.finish), ("", self.command)):
            f.addRow(text, w)
        body.addLayout(f, 1)
        self.box.addLayout(body)
        self.status = label("Schedules run while Sluice is open, including in the tray.", muted=True)
        self.box.addWidget(self.status)
        self.buttons(button("Cancel", self.reject), button("Save", self._save, primary=True))
        for w in (self.sched.toggled, self.stops.toggled, self.finish.currentIndexChanged):
            w.connect(self._enable)
        self.list.addItems([q["name"] for q in self.data])
        self.list.currentRowChanged.connect(self._switch)
        self.list.setCurrentRow(next((i for i, q in enumerate(self.data) if q["name"] == current), 0))

    def _enable(self):
        on = self.sched.isChecked()
        for w in (self.start, self.stops, *self.days):
            w.setEnabled(on)
        self.stop.setEnabled(on and self.stops.isChecked())
        self.command.setVisible(self.finish.currentData() == "command")

    def _store(self):
        if 0 <= self.row < len(self.data):
            q = self.data[self.row]
            name = self.name.text().strip() or q["name"]
            if name != q["name"] and all(o["name"] != name for o in self.data):
                self.names[name] = self.names.pop(q["name"])
                q["name"] = name
                self.list.item(self.row).setText(name)
            q.update(concurrent=self.conc.value(), scheduled=self.sched.isChecked(),
                     start=self.start.time().toString("HH:mm"),
                     stop=self.stop.time().toString("HH:mm") if self.stops.isChecked() else "",
                     days=[i for i, d in enumerate(self.days) if d.isChecked()],
                     on_finish=self.finish.currentData(), command=self.command.text())

    def _switch(self, row):
        self._store()
        self.row = row
        if row < 0:
            return
        q = self.data[row]
        self.name.setText(q["name"])
        self.conc.setValue(q["concurrent"])
        self.sched.setChecked(q["scheduled"])
        self.start.setTime(QTime.fromString(q["start"], "HH:mm"))
        self.stops.setChecked(bool(q["stop"]))
        self.stop.setTime(QTime.fromString(q["stop"] or "07:00", "HH:mm"))
        for i, d in enumerate(self.days):
            d.setChecked(i in q["days"])
        self.finish.setCurrentIndex(self.finish.findData(q["on_finish"]))
        self.command.setText(q["command"])
        self.delete.setEnabled(row > 0)
        self._enable()

    def _new(self):
        n = 1
        while any(q["name"] == f"Queue {n}" for q in self.data):
            n += 1
        q = new_queue(f"Queue {n}")
        self.names[q["name"]] = None
        self.data.append(q)
        self.list.addItem(q["name"])
        self.list.setCurrentRow(len(self.data) - 1)

    def _delete(self):
        row, self.row = self.list.currentRow(), -1
        self.names.pop(self.data[row]["name"])
        del self.data[row]
        self.list.takeItem(row)
        self._switch(self.list.currentRow())

    def _save(self):
        self._store()
        renamed = {old: new for new, old in self.names.items() if old}
        live = {q["name"]: q for q in self.m.queues}
        for q in self.data:
            old = live.get(self.names[q["name"]])
            q["running"] = bool(old and old["running"])
        with self.m.lock:
            for dl in self.m.items.values():
                dl.queue = renamed.get(dl.queue, self.data[0]["name"])
                self.m.save(dl)
            self.m.queues[:] = self.data
        self.m.save_queues()
        self.accept()


class SettingsDialog(Dialog):
    def __init__(self, parent, manager, token, extension_dir, tab=0):
        super().__init__(parent, "Settings", 640)
        self.m, s = manager, manager.settings
        tabs = QTabWidget()
        self.box.addWidget(tabs)

        def page(title):
            w = QWidget()
            f = form()
            f.setContentsMargins(16, 16, 16, 16)
            w.setLayout(f)
            tabs.addTab(w, title)
            return f

        def check(f, text, key):
            c = QCheckBox(text, checked=s[key])
            f.addRow("", c)
            self.checks[key] = c
        self.checks = {}
        g = page("General")
        self.theme = QComboBox()
        for key, text in (("system", "Follow the system"), ("light", "Light"), ("dark", "Dark")):
            self.theme.addItem(text, key)
        self.theme.setCurrentIndex(self.theme.findData(s["theme"]))
        g.addRow("Appearance", self.theme)
        check(g, "Offer links that I copy", "clipboard")
        check(g, "Show a message when a download ends", "notify")
        check(g, "Keep running in the tray when I close the window", "close_to_tray")
        check(g, "Continue unfinished downloads at start", "resume_on_start")
        self.scan = QLineEdit(s["scan_command"], placeholderText="for example: clamscan --no-summary {file}")
        g.addRow("Virus scan command", self.scan)

        n = page("Connection")
        self.conns = QSpinBox(minimum=1, maximum=32, value=s["connections"])
        self.retries = QSpinBox(maximum=100, value=s["max_retries"])
        self.timeout = QSpinBox(minimum=5, maximum=300, suffix=" s", value=s["timeout"])
        self.limit = QSpinBox(maximum=10_000_000, suffix=" KB/s", specialValueText="No limit", singleStep=100, value=s["limit"] // 1000)
        self.proxy = QComboBox()
        for key, text in (("system", "Use the system's proxy"), ("none", "No proxy"), ("manual", "This proxy:")):
            self.proxy.addItem(text, key)
        self.proxy.setCurrentIndex(self.proxy.findData(s["proxy_mode"]))
        self.proxy_url = QLineEdit(s["proxy_url"], placeholderText="http://user:pass@host:8080 or socks5://host:1080")
        self.agent = QLineEdit(s["user_agent"])
        for text, w in (("Connections per download", self.conns), ("Tries after an error", self.retries),
                        ("Time out after", self.timeout), ("Speed limit, when on", self.limit),
                        ("Proxy", self.proxy), ("", self.proxy_url), ("Identify as", self.agent)):
            n.addRow(text, w)

        c = page("Folders")
        self.folder = QLineEdit(s["folder"])
        c.addRow("Main folder", folder_row(self.folder, self))
        check(c, "Sort files into category folders", "use_category_folders")
        self.cats = self._table(["Category", "Folder", "File types"],
                                [(x["name"], x["folder"], x["exts"]) for x in s["categories"]])
        c.addRow(self.cats)
        c.addRow(self._table_buttons(self.cats))

        l = page("Site logins")
        l.addRow(label("Used automatically for the site and its subdomains. Stored unencrypted in a file only "
                       "your account can read.", muted=True))
        self.logins = self._table(["Site", "User name", "Password"],
                                  [(x["host"], x["user"], x["password"]) for x in s["logins"]])
        l.addRow(self.logins)
        l.addRow(self._table_buttons(self.logins))

        b = page("Browser")
        b.addRow(label("Install the extension, open its settings and paste this pairing code. The README has "
                       "the steps for Firefox and Chromium browsers.", muted=True))
        code = QLineEdit(token, readOnly=True)
        row = QHBoxLayout()
        row.addWidget(code)
        row.addWidget(button("Copy", lambda: QApplication.clipboard().setText(token)))
        b.addRow("Pairing code", row)
        where = QLineEdit(str(extension_dir), readOnly=True)
        b.addRow("Extension folder", where)
        check(b, "Ask before starting a download from the browser", "ask_browser")
        self.port = QSpinBox(minimum=1024, maximum=65535, value=s["port"])
        b.addRow("Port (after restart)", self.port)
        tabs.setCurrentIndex(tab)
        self.buttons(button("Cancel", self.reject), button("Save", self._save, primary=True))

    def _table(self, heads, rows):
        t = QTableWidget(0, len(heads))
        t.setHorizontalHeaderLabels(heads)
        t.horizontalHeader().setSectionResizeMode(QHeaderView.Stretch)
        t.verticalHeader().hide()
        t.setMinimumHeight(200)
        for r in rows:
            t.insertRow(t.rowCount())
            for i, v in enumerate(r):
                t.setItem(t.rowCount() - 1, i, QTableWidgetItem(v))
        return t

    def _table_buttons(self, t):
        row = QHBoxLayout()

        def add():
            t.insertRow(t.rowCount())
            for i in range(t.columnCount()):
                t.setItem(t.rowCount() - 1, i, QTableWidgetItem(""))
            t.editItem(t.item(t.rowCount() - 1, 0))
        row.addWidget(button("Add", add))
        row.addWidget(button("Remove", lambda: t.removeRow(t.currentRow())))
        row.addStretch()
        return row

    @staticmethod
    def _rows(t, *keys):
        out = []
        for r in range(t.rowCount()):
            vals = [(t.item(r, i).text().strip() if t.item(r, i) else "") for i in range(len(keys))]
            if vals[0]:
                out.append(dict(zip(keys, vals)))
        return out

    def _save(self):
        limit = self.limit.value() * 1000
        self.m.apply_settings(
            theme=self.theme.currentData(), scan_command=self.scan.text().strip(),
            connections=self.conns.value(), max_retries=self.retries.value(), timeout=self.timeout.value(),
            limit=limit, limit_on=self.m.settings["limit_on"] and limit > 0,
            proxy_mode=self.proxy.currentData(), proxy_url=self.proxy_url.text().strip(),
            user_agent=self.agent.text().strip(), folder=os.path.expanduser(self.folder.text().strip()),
            categories=self._rows(self.cats, "name", "folder", "exts"),
            logins=self._rows(self.logins, "host", "user", "password"), port=self.port.value(),
            **{k: c.isChecked() for k, c in self.checks.items()})
        self.accept()


class CountdownDialog(Dialog):
    def __init__(self, parent, text, seconds=60):
        super().__init__(parent, "Queue finished", 380)
        self.left, self.text = seconds, text
        self.msg = label()
        self.box.addWidget(self.msg)
        self.buttons(button("Do it now", self.accept), button("Cancel", self.reject, primary=True))
        self.timer = QTimer(self, interval=1000)
        self.timer.timeout.connect(self._tick)
        self.timer.start()
        self._show()

    def _show(self):
        self.msg.setText(f"{self.text} in {self.left} seconds.")

    def _tick(self):
        self.left -= 1
        self._show()
        if self.left <= 0:
            self.accept()

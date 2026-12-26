import os
import subprocess
import time
from collections import deque

from PySide6.QtCore import (QAbstractListModel, QModelIndex, QObject, QPointF, QRect, QRectF, QSize, Qt,
                            QTimer, QUrl, Signal)
from PySide6.QtGui import (QAction, QColor, QDesktopServices, QFont, QFontMetrics, QKeySequence, QPainter,
                           QPainterPath, QPen)
from PySide6.QtWidgets import (QAbstractItemView, QApplication, QCheckBox, QComboBox, QFileDialog,
                               QFormLayout, QHBoxLayout, QLineEdit, QListView, QListWidget,
                               QListWidgetItem, QMainWindow, QMenu, QMessageBox, QSpinBox, QSplitter,
                               QStyle, QStyledItemDelegate, QSystemTrayIcon, QToolButton, QVBoxLayout,
                               QWidget)

from ..engine.net import SCHEMES
from ..engine.naming import find_links
from ..engine.task import ACTIVE, DONE, ERROR, PAUSED, QUEUED
from . import theme
from .dialogs import (AddDialog, BatchDialog, CountdownDialog, GrabberDialog, MediaDialog, QueueDialog,
                      RefreshDialog, SettingsDialog, ZipDialog)
from .theme import C
from .util import button, label, size_text, time_text


def status_text(dl, task):
    if dl.status == ACTIVE:
        if dl.phase != "Downloading":
            return dl.phase + "…"
        got = size_text(dl.received)
        if dl.total:
            text = f"{dl.received * 100 / dl.total:.0f}% · {got} of {size_text(dl.total)}"
        else:
            text = got
        n = task.workers if task else 0
        return text + (f" · {n} connection{'s' if n != 1 else ''}" if n else "")
    if dl.status == DONE:
        return f"{size_text(dl.total)} · {dl.category}" + (f" · {dl.note}" if dl.note else "")
    if dl.status == ERROR:
        return dl.error
    if dl.status == QUEUED:
        return f"Waiting in {dl.queue}"
    return "Paused" + (f" · {size_text(dl.received)} of {size_text(dl.total)}" if dl.received else "")


def paint_lanes(p, rect, dl, task, radius=3):
    """Every segment is drawn where its bytes belong, so gaps show what is still missing."""
    p.setPen(Qt.NoPen)
    p.setBrush(QColor(C["track"]))
    p.drawRoundedRect(rect, radius, radius)
    if not dl.total:
        return
    lanes = task.lanes() if task else [(s[2], s[0], s[1], False) for s in dl.segments]
    if dl.status == DONE or not lanes:
        lanes = [(0, dl.total if dl.status == DONE else dl.received, dl.total, False)]
    path = QPainterPath()
    path.addRoundedRect(rect, radius, radius)
    p.save()
    p.setClipPath(path)
    color = QColor(C[{PAUSED: "amber", ERROR: "red"}.get(dl.status, "accent")])
    scale = rect.width() / dl.total
    for start, pos, end, busy in lanes:
        x, w = rect.left() + start * scale, (pos - start) * scale
        p.setBrush(color)
        p.drawRect(QRectF(x, rect.top(), w, rect.height()))
        if busy and pos < end:  # the moving front of a working connection
            p.setBrush(QColor(C["amber"]))
            p.drawRect(QRectF(x + w, rect.top(), 2.5, rect.height()))
    p.restore()


class Model(QAbstractListModel):
    def __init__(self):
        super().__init__()
        self.rows, self.tasks = [], {}

    def rowCount(self, parent=QModelIndex()):
        return 0 if parent.isValid() else len(self.rows)

    def data(self, index, role=Qt.DisplayRole):
        dl = self.rows[index.row()]
        if role == Qt.DisplayRole:
            return dl.filename or dl.url
        if role == Qt.UserRole:
            return dl
        if role == Qt.AccessibleTextRole:
            return f"{dl.filename or dl.url}, {status_text(dl, self.tasks.get(dl.id))}"
        if role == Qt.ToolTipRole:
            return dl.error or dl.path or dl.url

    def update(self, rows, tasks):
        self.tasks = tasks
        if [d.id for d in rows] == [d.id for d in self.rows]:
            self.rows = rows
            if rows:
                self.dataChanged.emit(self.index(0), self.index(len(rows) - 1))
            return
        old = self.persistentIndexList()
        self.layoutAboutToBeChanged.emit()
        ids = [self.rows[i.row()].id for i in old]
        self.rows = rows
        where = {d.id: i for i, d in enumerate(rows)}
        self.changePersistentIndexList(old, [self.index(where[i]) if i in where else QModelIndex() for i in ids])
        self.layoutChanged.emit()


class RowDelegate(QStyledItemDelegate):
    def sizeHint(self, option, index):
        return QSize(200, 66)

    def paint(self, p, option, index):
        dl = index.data(Qt.UserRole)
        task = index.model().tasks.get(dl.id)
        p.save()
        p.setRenderHint(QPainter.Antialiasing)
        r = option.rect.adjusted(8, 2, -8, -2)
        if option.state & QStyle.State_Selected:
            p.setPen(Qt.NoPen)
            p.setBrush(QColor(C["select"]))
            p.drawRoundedRect(r, 8, 8)
        name = {ERROR: "alert", DONE: "check"}.get(dl.status) or \
            theme.CATEGORY_ICON.get(dl.category, "film" if dl.kind == "media" else "file")
        tone = {ERROR: "red", DONE: "accent"}.get(dl.status, "muted")
        p.drawPixmap(r.left() + 10, r.top() + 11, theme.pixmap(name, C[tone], 22))
        right, left = r.right() - 12, r.left() + 44
        bold = QFont(option.font)
        bold.setWeight(QFont.DemiBold)
        fm, bfm = QFontMetrics(option.font), QFontMetrics(bold)
        side, side2 = "", ""
        if dl.status == ACTIVE and task and task.speed:
            side = size_text(task.speed) + "/s"
            if dl.total and task.speed > 1:
                side2 = time_text((dl.total - dl.received) / task.speed) + " left"
        elif dl.status == DONE:
            side = time.strftime("%d %b, %H:%M", time.localtime(dl.finished))
        wide = max(fm.horizontalAdvance(side), fm.horizontalAdvance(side2)) + (16 if side else 0)
        bar = dl.status in (ACTIVE, PAUSED, ERROR) and (dl.received or dl.status == ACTIVE)
        y = r.top() + (7 if bar else 12)
        p.setFont(bold)
        p.setPen(QColor(C["ink"]))
        width = right - left - wide
        p.drawText(QRect(left, y, width, 20), Qt.AlignVCenter,
                   bfm.elidedText(dl.filename or dl.url, Qt.ElideMiddle, width))
        p.setFont(option.font)
        p.drawText(QRect(right - wide, y, wide, 20), Qt.AlignVCenter | Qt.AlignRight, side)
        p.setPen(QColor(C["red" if dl.status == ERROR else "muted"]))
        p.drawText(QRect(left, y + 19, width, 20), Qt.AlignVCenter,
                   fm.elidedText(status_text(dl, task), Qt.ElideRight, width))
        p.setPen(QColor(C["muted"]))
        p.drawText(QRect(right - wide, y + 19, wide, 20), Qt.AlignVCenter | Qt.AlignRight, side2)
        if bar:
            paint_lanes(p, QRectF(left, r.bottom() - 11, right - left, 5), dl, task, 2.5)
        p.restore()


class LinkList(QListView):
    """Shows guidance when empty."""

    def paintEvent(self, e):
        super().paintEvent(e)
        if self.model().rowCount():
            return
        p = QPainter(self.viewport())
        p.setPen(QColor(C["muted"]))
        p.drawText(self.viewport().rect().adjusted(40, 0, -40, 0), Qt.AlignCenter | Qt.TextWordWrap,
                   self.property("empty") or "")


class Graph(QWidget):
    def __init__(self):
        super().__init__()
        self.setFixedHeight(76)
        self.values = []

    def paintEvent(self, e):
        p = QPainter(self)
        p.setRenderHint(QPainter.Antialiasing)
        w, h = self.width(), self.height()
        p.setPen(QPen(QColor(C["line"]), 1))
        p.drawLine(0, h - 1, w, h - 1)
        if len(self.values) < 2:
            return
        top = max(self.values) * 1.1 or 1
        step = w / 119
        x0 = w - (len(self.values) - 1) * step
        pts = [QPointF(x0 + i * step, h - 1 - v / top * (h - 16)) for i, v in enumerate(self.values)]
        line = QPainterPath(pts[0])
        for q in pts[1:]:
            line.lineTo(q)
        area = QPainterPath(line)
        area.lineTo(pts[-1].x(), h - 1)
        area.lineTo(pts[0].x(), h - 1)
        fill = QColor(C["accent"])
        fill.setAlpha(45)
        p.fillPath(area, fill)
        p.setPen(QPen(QColor(C["accent"]), 1.6))
        p.drawPath(line)
        p.setPen(QColor(C["muted"]))
        p.drawText(QRect(0, 0, w, 16), Qt.AlignLeft, f"Peak {size_text(max(self.values))}/s")


class LaneMap(QWidget):
    def __init__(self):
        super().__init__()
        self.setFixedHeight(22)
        self.dl = self.task = None

    def paintEvent(self, e):
        if self.dl:
            p = QPainter(self)
            p.setRenderHint(QPainter.Antialiasing)
            paint_lanes(p, QRectF(self.rect()).adjusted(0, 2, 0, -2), self.dl, self.task, 4)


class Detail(QWidget):
    def __init__(self, manager):
        super().__init__()
        self.setObjectName("detail")
        self.setAttribute(Qt.WA_StyledBackground)
        self.m, self.dl, self.history = manager, None, {}
        box = QVBoxLayout(self)
        box.setContentsMargins(18, 16, 18, 16)
        box.setSpacing(10)
        self.title = label()
        f = self.title.font()
        f.setPointSizeF(f.pointSizeF() + 2)
        f.setWeight(QFont.DemiBold)
        self.title.setFont(f)
        self.state = label(muted=True)
        self.lanes, self.graph = LaneMap(), Graph()
        for w in (self.title, self.state, self.lanes, self.graph):
            box.addWidget(w)
        facts = QFormLayout()
        facts.setSpacing(6)
        self.facts = {k: label() for k in ("From", "Saved to", "Resume", "Time", "Queue")}
        for k, v in self.facts.items():
            v.setTextInteractionFlags(Qt.TextSelectableByMouse)
            facts.addRow(label(k, muted=True), v)
        box.addLayout(facts)
        self.limit = QSpinBox(maximum=10_000_000, suffix=" KB/s", specialValueText="No limit", singleStep=100)
        self.limit.setKeyboardTracking(False)
        self.limit.valueChanged.connect(self._limit)
        self.limit_row = QWidget()
        row = QHBoxLayout(self.limit_row)
        row.setContentsMargins(0, 0, 0, 0)
        row.addWidget(label("Speed limit", muted=True, wrap=False))
        row.addWidget(self.limit, 1)
        box.addWidget(self.limit_row)
        box.addStretch()

    def _limit(self, v):
        if self.dl and self.dl.limit != v * 1000:
            self.m.set_limit(self.dl.id, v * 1000)

    def sample(self, tasks):
        for i, t in tasks.items():
            self.history.setdefault(i, deque(maxlen=120)).append(t.speed)

    def show_item(self, dl, task):
        self.setVisible(dl is not None)
        if dl is None:
            self.dl = None
            return
        if dl is not self.dl:
            self.dl = dl
            self.limit.blockSignals(True)
            self.limit.setValue(dl.limit // 1000)
            self.limit.blockSignals(False)

        def soft(text):  # let long names and paths wrap
            return "".join(c + ("\u200b" if c in "/_-.&=?" else "") for c in text)
        self.title.setText(soft(dl.filename or dl.url))
        self.state.setText(status_text(dl, task))
        self.lanes.dl, self.lanes.task = dl, task
        self.lanes.setVisible(dl.status != DONE and bool(dl.total))
        self.lanes.update()
        self.graph.values = list(self.history.get(dl.id, ()))
        self.graph.setVisible(len(self.graph.values) > 1)
        self.graph.update()
        self.facts["From"].setText(QUrl(dl.url).host())
        self.facts["From"].setToolTip(dl.url)
        self.facts["Saved to"].setText(soft(dl.path or dl.folder or "Chosen when it starts"))
        self.facts["Resume"].setText({True: "Yes", False: "No, starts over", None: "Not known yet"}[dl.resumable]
                                     if dl.kind == "file" else "Yes")
        avg = f", {size_text(dl.received / dl.elapsed)}/s on average" if dl.elapsed > 1 and dl.status == DONE else ""
        self.facts["Time"].setText(time_text(dl.elapsed) + avg)
        self.facts["Queue"].setText(dl.queue)
        self.limit_row.setVisible(dl.status != DONE)


class Bridge(QObject):
    event = Signal(str, object)
    request = Signal(str, object)


class Window(QMainWindow):
    def __init__(self, manager, bridge, token, extension_dir):
        super().__init__()
        self.m, self.bridge, self.token, self.extension_dir = manager, bridge, token, extension_dir
        self.really_quit = False
        self.setWindowTitle("Sluice")
        self.resize(1120, 680)
        self.setAcceptDrops(True)
        self._build()
        self._tray()
        bridge.event.connect(self._event)
        bridge.request.connect(self._request)
        self.clip = QApplication.clipboard()
        self.last_clip = self.clip.text()
        self.clip.dataChanged.connect(self._clipboard)
        QApplication.styleHints().colorSchemeChanged.connect(lambda _: self._retheme())
        self.timer = QTimer(self, interval=500)
        self.timer.timeout.connect(self.refresh)
        self.timer.start()
        self.refresh()

    # -- layout ------------------------------------------------------------------------------
    def _action(self, name, text, slot, key=None):
        a = QAction(text, self)
        a.triggered.connect(lambda: slot())
        if key:
            a.setShortcut(QKeySequence(key))
        a.icon_name = name
        self.addAction(a)
        return a

    def _build(self):
        self.actions_ = dict(
            resume=self._action("play", "Start", self.resume, "Ctrl+R"),
            pause=self._action("pause", "Pause", self.pause, "Ctrl+P"),
            remove=self._action("trash", "Remove", self.remove, "Del"),
            open=self._action("file", "Open file", self.open_file),
            folder=self._action("folder", "Open folder", self.open_folder),
            enqueue=self._action("lines", "Put in queue", self.enqueue),
            up=self._action("lines", "Move earlier in queue", lambda: self._each(lambda d: self.m.move(d.id, -1))),
            later=self._action("lines", "Move later in queue", lambda: self._each(lambda d: self.m.move(d.id, 1))),
            restart=self._action("down", "Start over", self.restart),
            relink=self._action("globe", "Refresh link…", lambda: RefreshDialog(self, self.m, self.current()).exec()),
            copy=self._action("lines", "Copy link", self.copy_link),
            zip=self._action("box", "Look inside archive…", lambda: ZipDialog(self, self.m, self.current()).exec()),
            add=self._action("add", "Single link…", lambda: self.add_link(), "Ctrl+N"),
            batch=self._action("lines", "Many links…", lambda: BatchDialog(self, self.m).exec(), "Ctrl+B"),
            media=self._action("film", "Video from a page…", lambda: MediaDialog(self, self.m).exec(), "Ctrl+M"),
            grab=self._action("globe", "Files from a site…", lambda: GrabberDialog(self, self.m).exec(), "Ctrl+G"),
            queues=self._action("clock", "Queues", self.edit_queues, "Ctrl+T"),
            settings=self._action("gear", "Settings", self.edit_settings, "Ctrl+,"),
            export=self._action("file", "Export links…", self.export),
            clear=self._action("check", "Clear finished from list", self.clear_finished),
            quit=self._action("down", "Quit Sluice", self.quit, "Ctrl+Q"))
        a = self.actions_
        root = QWidget()
        outer = QVBoxLayout(root)
        outer.setContentsMargins(0, 0, 0, 0)
        outer.setSpacing(0)

        top = QHBoxLayout()
        top.setContentsMargins(14, 12, 14, 12)
        top.setSpacing(8)
        self.paste = QLineEdit(placeholderText="Paste a link and press Enter")
        self.paste.setClearButtonEnabled(True)
        self.paste.returnPressed.connect(self._paste)
        self.new = button("New", lambda: None, primary=True)
        self.new.setAutoDefault(False)
        menu = QMenu(self)
        for k in ("add", "batch", "media", "grab"):
            menu.addAction(a[k])
        self.new.setMenu(menu)
        top.addWidget(self.new)
        top.addWidget(self.paste, 1)
        self.tools = []

        def tool(action, text=True):
            b = QToolButton()
            b.setDefaultAction(action)
            b.setToolButtonStyle(Qt.ToolButtonTextBesideIcon if text else Qt.ToolButtonIconOnly)
            b.setIconSize(QSize(18, 18))
            top.addWidget(b)
            self.tools.append(b)
        for k in ("resume", "pause", "remove"):
            tool(a[k])
        self.throttle = self._action("gauge", "Limit speed", self.toggle_limit)
        self.throttle.setCheckable(True)
        tool(self.throttle)
        tool(a["queues"])
        tool(a["settings"], False)
        outer.addLayout(top)

        self.side = QListWidget(objectName="side")
        self.side.setFixedWidth(196)
        self.side.setIconSize(QSize(18, 18))
        self.side.currentItemChanged.connect(lambda *_: self.refresh())
        self.side.setContextMenuPolicy(Qt.CustomContextMenu)
        self.side.customContextMenuRequested.connect(self._side_menu)

        middle = QWidget()
        mid = QVBoxLayout(middle)
        mid.setContentsMargins(0, 0, 0, 0)
        mid.setSpacing(6)
        bar = QHBoxLayout()
        bar.setContentsMargins(12, 0, 12, 0)
        self.search = QLineEdit(placeholderText="Search downloads")
        self.search.textChanged.connect(lambda _: self.refresh())
        self.sort = QComboBox()
        for key, text in (("new", "Newest first"), ("name", "By name"), ("size", "Largest first"), ("order", "Queue order")):
            self.sort.addItem(text, key)
        self.sort.currentIndexChanged.connect(lambda _: self.refresh())
        self.run_queue = button("Start queue", self._toggle_queue)
        bar.addWidget(self.search, 1)
        bar.addWidget(self.sort)
        bar.addWidget(self.run_queue)
        mid.addLayout(bar)
        self.model = Model()
        self.list = LinkList(objectName="list")
        self.list.setModel(self.model)
        self.list.setItemDelegate(RowDelegate())
        self.list.setSelectionMode(QAbstractItemView.ExtendedSelection)
        self.list.setVerticalScrollMode(QAbstractItemView.ScrollPerPixel)
        self.list.setUniformItemSizes(True)
        self.list.setMouseTracking(True)
        self.list.setContextMenuPolicy(Qt.CustomContextMenu)
        self.list.customContextMenuRequested.connect(self._menu)
        self.list.activated.connect(lambda _: self._activate())
        self.list.selectionModel().selectionChanged.connect(lambda *_: self._selection())
        mid.addWidget(self.list, 1)
        self.detail = Detail(self.m)
        self.split = QSplitter()
        self.split.addWidget(self.side)
        self.split.addWidget(middle)
        self.split.addWidget(self.detail)
        self.split.setStretchFactor(1, 1)
        self.split.setSizes([196, 620, 300])
        self.split.setChildrenCollapsible(False)
        self.detail.setMinimumWidth(260)
        outer.addWidget(self.split, 1)
        self.setCentralWidget(root)
        self.total = label(muted=True, wrap=False)
        self.statusBar().addWidget(self.total)
        self._fill_side()
        self._icons()

    def _icons(self):
        for act in [*self.actions_.values(), self.throttle]:
            act.setIcon(theme.icon(act.icon_name))

    def _retheme(self):
        theme.apply(QApplication.instance(), self.m.settings["theme"])
        self._icons()
        self._fill_side()

    def _fill_side(self):
        keep = self.view()
        self.side.blockSignals(True)
        self.side.clear()

        def head(text):
            it = QListWidgetItem(text)
            it.setFlags(Qt.NoItemFlags)
            self.side.addItem(it)

        def row(text, icon, key):
            it = QListWidgetItem(theme.icon(icon), text)
            it.setData(Qt.UserRole, key)
            it.setData(Qt.UserRole + 1, text)
            self.side.addItem(it)
            if key == keep:
                self.side.setCurrentItem(it)
        head("Downloads")
        for text, icon, key in (("All", "down", "all"), ("In progress", "play", "open"),
                                ("Finished", "check", DONE), ("Failed", "alert", ERROR)):
            row(text, icon, ("status", key))
        head("Categories")
        for c in self.m.settings["categories"] + [{"name": "Other"}]:
            row(c["name"], theme.CATEGORY_ICON.get(c["name"], "file"), ("category", c["name"]))
        head("Queues")
        for q in self.m.queues:
            row(q["name"], "clock" if q["scheduled"] else "lines", ("queue", q["name"]))
        if self.side.currentItem() is None:
            self.side.setCurrentRow(1)
        self.side.blockSignals(False)

    def view(self):
        it = self.side.currentItem()
        return it.data(Qt.UserRole) if it and it.data(Qt.UserRole) else ("status", "all")

    @staticmethod
    def _matches(dl, view):
        kind, key = view
        if kind == "category":
            return dl.category == key
        if kind == "queue":
            return dl.queue == key and dl.status != DONE
        return key == "all" or dl.status == key or key == "open" and dl.status in (ACTIVE, PAUSED, QUEUED)

    # -- refresh -------------------------------------------------------------------------------
    def refresh(self):
        items, tasks = self.m.snapshot()
        view, text = self.view(), self.search.text().lower()
        rows = [d for d in items if self._matches(d, view) and text in (d.filename + d.url).lower()]
        rows.sort(key={"new": lambda d: -d.added, "name": lambda d: (d.filename or d.url).lower(),
                       "size": lambda d: -(d.total or 0), "order": lambda d: (d.status == DONE, d.order)}
                  [self.sort.currentData()])
        self.list.setProperty("empty", "Nothing matches your search." if text else
                              "No downloads here yet. Paste a link above, drop one on this window, "
                              "or use the browser extension.")
        self.model.update(rows, tasks)
        self.detail.sample(tasks)
        self._selection()
        for i in range(self.side.count()):
            it = self.side.item(i)
            key = it.data(Qt.UserRole)
            if key:
                n = sum(self._matches(d, key) for d in items)
                it.setText(it.data(Qt.UserRole + 1) + (f"  {n}" if n else ""))
        speed = sum(t.speed for t in tasks.values())
        s = self.m.settings
        limit = f" · limited to {size_text(s['limit'])}/s" if s["limit_on"] else ""
        self.total.setText((f"{len(tasks)} active · {size_text(speed)}/s" if tasks else "Idle") + limit)
        self.throttle.setChecked(s["limit_on"])
        if self.tray:
            self.tray.setToolTip(f"Sluice: {self.total.text()}")
        q = self.m.queue(view[1]) if view[0] == "queue" else None
        self.run_queue.setVisible(q is not None)
        if q:
            self.run_queue.setText("Stop queue" if q["running"] else "Start queue")

    def selected(self):
        return [i.data(Qt.UserRole) for i in self.list.selectionModel().selectedIndexes()]

    def current(self):
        sel = self.selected()
        return sel[0] if len(sel) == 1 else None

    def _selection(self):
        sel, dl = self.selected(), self.current()
        self.detail.show_item(dl, self.m.tasks.get(dl.id) if dl else None)
        a, tasks = self.actions_, self.m.tasks
        a["resume"].setEnabled(any(d.id not in tasks and d.status != DONE for d in sel))
        a["pause"].setEnabled(any(d.id in tasks or d.status == QUEUED for d in sel))
        a["remove"].setEnabled(bool(sel))
        a["open"].setEnabled(bool(dl and dl.status == DONE and os.path.exists(dl.path)))
        a["folder"].setEnabled(bool(dl and dl.folder and os.path.isdir(dl.folder)))
        a["relink"].setEnabled(bool(dl and dl.status != DONE))
        a["zip"].setEnabled(bool(dl and (dl.filename or dl.url).lower().endswith(".zip")))
        a["up"].setEnabled(bool(dl and dl.status == QUEUED))
        a["later"].setEnabled(bool(dl and dl.status == QUEUED))
        for k in ("restart", "copy"):
            a[k].setEnabled(bool(sel))
        a["enqueue"].setEnabled(any(d.id not in tasks and d.status in (PAUSED, ERROR) for d in sel))

    # -- commands ------------------------------------------------------------------------------
    def _each(self, fn):
        for d in self.selected():
            fn(d)
        self.refresh()

    def resume(self):
        self._each(lambda d: self.m.start(d.id))

    def pause(self):
        self._each(lambda d: self.m.pause(d.id))

    def enqueue(self):
        self._each(lambda d: d.id not in self.m.tasks and self.m.enqueue(d.id))

    def remove(self):
        sel = self.selected()
        if not sel:
            return
        box = QMessageBox(self)
        box.setWindowTitle("Remove downloads")
        box.setText(f"Remove {len(sel)} downloads from the list?" if len(sel) > 1
                    else f"Remove “{sel[0].filename or sel[0].url}” from the list?")
        box.setInformativeText("Unfinished data is deleted. Finished files stay on your disk.")
        tick = QCheckBox("Also delete the finished files")
        if any(d.status == DONE for d in sel):
            box.setCheckBox(tick)
        yes = box.addButton("Remove", QMessageBox.DestructiveRole)
        box.addButton(QMessageBox.Cancel)
        box.exec()
        if box.clickedButton() is yes:
            self._each(lambda d: self.m.remove(d.id, tick.isChecked()))

    def restart(self):
        self._each(lambda d: self.m.restart(d.id))

    def open_file(self):
        dl = self.current()
        if dl and os.path.exists(dl.path):
            QDesktopServices.openUrl(QUrl.fromLocalFile(dl.path))

    def open_folder(self):
        dl = self.current()
        if dl:
            QDesktopServices.openUrl(QUrl.fromLocalFile(dl.folder))

    def _activate(self):
        dl = self.current()
        if dl and dl.status == DONE:
            self.open_file()
        elif dl:
            self.m.pause(dl.id) if dl.id in self.m.tasks else self.m.start(dl.id)

    def copy_link(self):
        self.last_clip = "\n".join(d.url for d in self.selected())
        self.clip.setText(self.last_clip)

    def clear_finished(self):
        for d in self.m.snapshot()[0]:
            if d.status == DONE:
                self.m.remove(d.id)
        self.refresh()

    def export(self):
        path, _ = QFileDialog.getSaveFileName(self, "Export links", "links.txt", "Text files (*.txt)")
        if path:
            with open(path, "w") as f:
                f.writelines(d.url + "\n" for d in self.selected() or self.m.snapshot()[0])

    def toggle_limit(self):
        s = self.m.settings
        if not s["limit"] and not s["limit_on"]:
            self.edit_settings(tab=1)
            if not s["limit"]:
                self.throttle.setChecked(False)
                return
        self.m.apply_settings(limit_on=not s["limit_on"])
        self.refresh()

    def edit_queues(self):
        kind, name = self.view()
        QueueDialog(self, self.m, name if kind == "queue" else "Main").exec()
        self._fill_side()
        self.refresh()

    def edit_settings(self, tab=0):
        if SettingsDialog(self, self.m, self.token, self.extension_dir, tab).exec():
            self._retheme()
            self.refresh()

    def _toggle_queue(self):
        name = self.view()[1]
        self.m.stop_queue(name) if self.m.queue(name)["running"] else self.m.start_queue(name)
        self.refresh()

    def _paste(self):
        text = self.paste.text().strip()
        if text:
            self.paste.clear()
            self.add_link(text)

    def add_link(self, url="", **extra):
        if not url:
            links = find_links(self.clip.text())
            url = links[0] if len(links) == 1 else ""
        dialog = AddDialog(self, self.m, url, **extra)
        dialog.exec()
        self.refresh()
        if dialog.made:
            for i, d in enumerate(self.model.rows):
                if d is dialog.made:
                    self.list.setCurrentIndex(self.model.index(i))

    def _menu(self, pos):
        if not self.selected():
            return
        menu, a = QMenu(self), self.actions_
        for k in ("open", "folder", None, "resume", "pause", "restart", None, "enqueue", "up", "later",
                  None, "relink", "copy", "zip", None, "remove"):
            menu.addAction(a[k]) if k else menu.addSeparator()
        menu.exec(self.list.viewport().mapToGlobal(pos))

    def _side_menu(self, pos):
        menu = QMenu(self)
        for k in ("queues", "export", "clear", "quit"):
            menu.addAction(self.actions_[k])
        menu.exec(self.side.viewport().mapToGlobal(pos))

    # -- events --------------------------------------------------------------------------------
    def dragEnterEvent(self, e):
        if e.mimeData().hasUrls() or e.mimeData().hasText():
            e.acceptProposedAction()

    def dropEvent(self, e):
        md = e.mimeData()
        links = [u.toString() for u in md.urls() if u.scheme() in SCHEMES] or find_links(md.text())
        e.acceptProposedAction()
        QTimer.singleShot(0, lambda: self._offer(links))

    def _offer(self, links):
        if len(links) == 1:
            self.add_link(links[0])
        elif links:
            BatchDialog(self, self.m, "\n".join(links)).exec()

    def _clipboard(self):
        text = self.clip.text()
        if not self.m.settings["clipboard"] or text == self.last_clip or QApplication.activeModalWidget():
            return
        self.last_clip = text
        links = find_links(text) if len(text) < 100_000 else []
        exts = {x for c in self.m.settings["categories"] for x in c["exts"].split()}
        links = [u for u in links if u.split("?")[0].rsplit(".", 1)[-1].lower() in exts]
        if links:
            self._front()
            self._offer(links)

    def _request(self, action, p):
        """From the browser or a second `sluice` command."""
        extra = {k: str(p.get(k) or "") for k in ("referer", "cookies", "user_agent")}
        if action == "show":
            return self._front()
        if action == "add" and not (p.get("ask", True) and self.m.settings["ask_browser"]):
            self.m.add(p["url"], filename=str(p.get("filename") or ""), **extra)
            return self.refresh()
        self._front()
        if action == "add":
            self.add_link(p["url"], filename=str(p.get("filename") or ""), **extra)
        elif action == "batch":
            BatchDialog(self, self.m, "\n".join(p["urls"]), **extra).exec()
        elif action == "media":
            MediaDialog(self, self.m, p["url"], extra["referer"]).exec()

    def _front(self):
        self.showNormal() if self.isMinimized() else self.show()
        self.raise_()
        self.activateWindow()

    def _event(self, event, item):
        self.refresh()
        if event == "queue_finished":
            self._queue_done(item)
        elif self.tray and self.m.settings["notify"]:
            if event == "done":
                self.tray.showMessage("Download finished", item.filename, theme.app_icon())
            else:
                self.tray.showMessage("Download failed", f"{item.filename or item.url}\n{item.error}",
                                      QSystemTrayIcon.Warning)

    def _queue_done(self, q):
        what = q["on_finish"]
        if what == "command" and q["command"]:
            subprocess.Popen(q["command"], shell=True, start_new_session=True)
        elif what in ("quit", "suspend", "shutdown"):
            text = {"quit": "Sluice will close", "suspend": "The computer will be suspended",
                    "shutdown": "The computer will turn off"}[what]
            self._front()
            if CountdownDialog(self, text).exec():
                if what == "suspend":
                    subprocess.Popen(["systemctl", "suspend"])
                    return
                self.quit()
                if what == "shutdown":
                    subprocess.Popen(["systemctl", "poweroff"])

    def _tray(self):
        self.tray = None
        if not QSystemTrayIcon.isSystemTrayAvailable():
            return
        self.tray = QSystemTrayIcon(theme.app_icon(), self)
        menu = QMenu(self)
        menu.addAction("Show Sluice").triggered.connect(self._front)
        menu.addAction("Pause all").triggered.connect(lambda: [self.m.pause(i) for i in self.m.snapshot()[1]])
        menu.addAction(self.throttle)
        menu.addSeparator()
        menu.addAction(self.actions_["quit"])
        self.tray.setContextMenu(menu)
        self.tray.activated.connect(lambda why: why == QSystemTrayIcon.Trigger and self._front())
        self.tray.show()

    def closeEvent(self, e):
        if self.tray and self.m.settings["close_to_tray"] and not self.really_quit:
            self.hide()
            e.ignore()
        else:
            e.accept()
            QApplication.quit()

    def quit(self):
        self.really_quit = True
        QApplication.quit()

"""Colours, stylesheet and the line icons (all drawn here)."""
from pathlib import Path

from PySide6.QtCore import QByteArray, QRectF, Qt
from PySide6.QtGui import QColor, QGuiApplication, QIcon, QPainter, QPalette, QPixmap
from PySide6.QtSvg import QSvgRenderer

LIGHT = dict(bg="#F1F4F3", panel="#FFFFFF", ink="#17211F", muted="#5D6B67", line="#D9E0DD",
             accent="#0B7A6F", on_accent="#FFFFFF", select="#DDEFEC", track="#E3E9E7",
             amber="#A8620A", red="#B5382B")
DARK = dict(bg="#121817", panel="#1A2221", ink="#E6ECEA", muted="#94A39F", line="#2C3735",
            accent="#43BBAB", on_accent="#0C1514", select="#20403C", track="#2A3533",
            amber="#E0A34B", red="#EE7F70")
C = dict(LIGHT)

_ICONS = {
    "add": '<path d="M12 5v14M5 12h14"/>',
    "play": '<path d="M8 5.5v13l10-6.5z"/>',
    "pause": '<path d="M8.5 6v12M15.5 6v12"/>',
    "trash": '<path d="M5 7h14M10 7V4.5h4V7M7 7l1 12.5h8L17 7"/>',
    "gear": '<circle cx="12" cy="12" r="3"/><path d="M12 3v3M12 18v3M3 12h3M18 12h3M5.6 5.6l2.2 2.2M16.2 16.2l2.2 2.2M18.4 5.6l-2.2 2.2M7.8 16.2l-2.2 2.2"/>',
    "clock": '<circle cx="12" cy="12" r="8"/><path d="M12 7.5V12l3 2"/>',
    "globe": '<circle cx="12" cy="12" r="8"/><path d="M4 12h16M12 4c-5 5-5 11 0 16M12 4c5 5 5 11 0 16"/>',
    "film": '<rect x="4" y="6" width="16" height="12" rx="2"/><path d="M10.5 9.5v5l4-2.5z"/>',
    "lines": '<path d="M5 7h14M5 12h14M5 17h9"/>',
    "folder": '<path d="M4 18V6.5h5.5l2 2.5H20v9z"/>',
    "file": '<path d="M7 4h7l4 4v12H7zM14 4v4h4"/>',
    "check": '<path d="M5 12.5l4.5 4.5L19 7.5"/>',
    "alert": '<path d="M12 5v9M12 18v.5"/>',
    "gauge": '<path d="M5 17a8 8 0 1 1 14 0M12 14l4-5"/>',
    "down": '<path d="M12 4v11M7.5 11l4.5 4.5L16.5 11M5 20h14"/>',
    "box": '<path d="M5 8h14v11H5zM4 5h16v3H4zM10 12h4"/>',
    "note": '<path d="M9 17V6l9-2v11"/><circle cx="7" cy="17" r="2"/><circle cx="16" cy="15" r="2"/>',
    "image": '<rect x="4" y="5" width="16" height="14" rx="2"/><path d="M4 16l5-5 4 4 2-2 5 4"/>',
    "app": '<rect x="4" y="5" width="16" height="14" rx="2"/><path d="M4 9h16M8 13l2 2-2 2"/>',
}
CATEGORY_ICON = {"Archives": "box", "Documents": "file", "Music": "note", "Programs": "app",
                 "Video": "film", "Pictures": "image"}


def pixmap(name, color, size=20, ratio=2.0):
    svg = (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="{color}" '
           f'stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">{_ICONS[name]}</svg>')
    pm = QPixmap(int(size * ratio), int(size * ratio))
    pm.fill(Qt.transparent)
    p = QPainter(pm)
    QSvgRenderer(QByteArray(svg.encode())).render(p, QRectF(pm.rect()))
    p.end()
    pm.setDevicePixelRatio(ratio)
    return pm


def icon(name, role="ink"):
    ic = QIcon(pixmap(name, C[role]))
    ic.addPixmap(pixmap(name, C["line"] if role == "ink" else C["muted"]), QIcon.Disabled)
    return ic


def app_icon():
    """Three lanes of different lengths passing a gate."""
    out = QIcon()
    for size in (16, 24, 32, 48, 64, 128, 256):
        pm = QPixmap(size, size)
        pm.fill(Qt.transparent)
        p = QPainter(pm)
        p.setRenderHint(QPainter.Antialiasing)
        p.scale(size / 64, size / 64)
        p.setPen(Qt.NoPen)
        p.setBrush(QColor("#0B7A6F"))
        p.drawRoundedRect(QRectF(3, 3, 58, 58), 15, 15)
        p.setBrush(QColor("#FFFFFF"))
        for x, h in ((14, 22), (27.5, 34), (41, 15)):
            p.drawRoundedRect(QRectF(x, 13, 9, h), 4.5, 4.5)
        p.setBrush(QColor("#F2B45A"))
        p.drawRoundedRect(QRectF(13, 50, 38, 4.5), 2.2, 2.2)
        p.end()
        out.addPixmap(pm)
    return out


def apply(app, mode="system"):
    dark = mode == "dark" or (mode == "system" and
                              QGuiApplication.styleHints().colorScheme() == Qt.ColorScheme.Dark)
    C.clear()
    C.update(DARK if dark else LIGHT)
    app.setStyle("Fusion")
    pal = QPalette()
    for role, key in ((QPalette.Window, "bg"), (QPalette.Base, "panel"), (QPalette.AlternateBase, "bg"),
                      (QPalette.Button, "panel"), (QPalette.WindowText, "ink"), (QPalette.Text, "ink"),
                      (QPalette.ButtonText, "ink"), (QPalette.Highlight, "accent"),
                      (QPalette.HighlightedText, "on_accent"), (QPalette.ToolTipBase, "panel"),
                      (QPalette.ToolTipText, "ink"), (QPalette.PlaceholderText, "muted"),
                      (QPalette.Link, "accent"), (QPalette.Mid, "line"), (QPalette.Accent, "accent")):
        pal.setColor(role, QColor(C[key]))
    for role in (QPalette.WindowText, QPalette.Text, QPalette.ButtonText):
        pal.setColor(QPalette.Disabled, role, QColor(C["muted"]))
    app.setPalette(pal)
    app.setStyleSheet("""
    QToolTip {{ color: {ink}; background: {panel}; border: 1px solid {line}; padding: 4px; }}
    #side {{ background: {bg}; border: none; outline: 0; }}
    #side::item {{ padding: 6px 8px; border-radius: 6px; margin: 1px 8px; color: {ink}; }}
    #side::item:selected {{ background: {select}; color: {ink}; }}
    #side::item:disabled {{ color: {muted}; }}
    #list {{ background: {panel}; border: none; border-left: 1px solid {line}; outline: 0; }}
    #detail {{ background: {panel}; border-left: 1px solid {line}; }}
    #detail QLabel {{ background: transparent; }}
    QLabel[muted="true"] {{ color: {muted}; }}
    QLabel[bad="true"] {{ color: {red}; }}
    QLineEdit, QPlainTextEdit, QSpinBox, QComboBox, QTimeEdit {{ background: {panel};
        border: 1px solid {line}; border-radius: 6px; padding: 5px 8px; min-height: 20px;
        selection-background-color: {accent}; selection-color: {on_accent}; }}
    QLineEdit:focus, QPlainTextEdit:focus, QSpinBox:focus, QComboBox:focus, QTimeEdit:focus {{ border-color: {accent}; }}
    QComboBox {{ padding-right: 22px; }}
    QComboBox::drop-down {{ border: none; width: 22px; }}
    QComboBox::down-arrow {{ image: url({assets}/down-{mode}.svg); width: 10px; height: 10px; }}
    QSpinBox, QTimeEdit {{ padding-right: 24px; }}
    QSpinBox::up-button, QTimeEdit::up-button {{ subcontrol-position: top right; border: none; width: 20px; height: 14px; margin-top: 2px; }}
    QSpinBox::down-button, QTimeEdit::down-button {{ subcontrol-position: bottom right; border: none; width: 20px; height: 14px; margin-bottom: 2px; }}
    QSpinBox::up-arrow, QTimeEdit::up-arrow {{ image: url({assets}/up-{mode}.svg); width: 10px; height: 10px; }}
    QSpinBox::down-arrow, QTimeEdit::down-arrow {{ image: url({assets}/down-{mode}.svg); width: 10px; height: 10px; }}
    QDialog QListWidget, QTableWidget {{ background: {panel}; border: 1px solid {line}; border-radius: 6px; outline: 0; gridline-color: {line}; }}
    QDialog QListWidget::item {{ padding: 4px 6px; }}
    QDialog QListWidget::item:selected, QTableWidget::item:selected {{ background: {select}; color: {ink}; }}
    QHeaderView::section {{ background: {bg}; color: {muted}; border: none; border-bottom: 1px solid {line}; padding: 5px 8px; }}
    QTabWidget::pane {{ border: 1px solid {line}; border-radius: 6px; }}
    QTabBar::tab {{ background: transparent; color: {muted}; padding: 7px 14px; border-bottom: 2px solid transparent; }}
    QTabBar::tab:selected {{ color: {ink}; border-bottom-color: {accent}; }}
    QTabBar::tab:focus {{ color: {accent}; }}
    QPushButton {{ background: {panel}; border: 1px solid {line}; border-radius: 6px; padding: 6px 14px; }}
    QPushButton:hover {{ border-color: {accent}; }}
    QPushButton:focus {{ border-color: {accent}; }}
    QPushButton:disabled {{ color: {muted}; border-color: {line}; }}
    QPushButton[primary="true"] {{ background: {accent}; color: {on_accent}; border-color: {accent}; font-weight: 600; }}
    QPushButton[primary="true"]:disabled {{ background: {track}; color: {muted}; border-color: {track}; }}
    QToolButton {{ border: 1px solid transparent; border-radius: 6px; padding: 5px 8px; background: transparent; }}
    QToolButton:hover {{ background: {select}; }}
    QToolButton:focus {{ border-color: {accent}; }}
    QToolButton:checked {{ background: {select}; }}
    QToolButton::menu-indicator {{ image: none; width: 0; }}
    QMenu {{ background: {panel}; border: 1px solid {line}; padding: 4px; }}
    QMenu::item {{ padding: 6px 22px 6px 10px; border-radius: 4px; }}
    QMenu::item:selected {{ background: {select}; color: {ink}; }}
    QMenu::item:disabled {{ color: {muted}; }}
    QMenu::separator {{ height: 1px; background: {line}; margin: 4px 6px; }}
    QStatusBar {{ color: {muted}; padding-left: 14px; border-top: 1px solid {line}; }}
    QStatusBar::item {{ border: none; }}
    QSplitter::handle {{ background: {bg}; }}
    """.format(**C, mode="dark" if dark else "light",
                assets=(Path(__file__).parent / "assets").as_posix()))

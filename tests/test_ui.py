import os
import tempfile
import time
import unittest
from pathlib import Path

os.environ.setdefault("QT_QPA_PLATFORM", "offscreen")
from PySide6.QtCore import Qt
from PySide6.QtWidgets import QApplication

from sluice.engine.manager import Manager
from sluice.ui import dialogs, theme
from sluice.ui.window import Bridge, Window
from tests.site import Site

app = QApplication.instance() or QApplication([])


class Ui(unittest.TestCase):
    def setUp(self):
        self.site, self.tmp, self.bridge = Site(), tempfile.TemporaryDirectory(), Bridge()
        self.m = Manager(self.tmp.name + "/h", self.bridge.event.emit)
        self.m.apply_settings(folder=self.tmp.name + "/dl", proxy_mode="none", ask_browser=False)
        theme.apply(app, "light")
        self.w = Window(self.m, self.bridge, "t", Path("."))
        self.w.show()

    def tearDown(self):
        self.w.timer.stop()
        self.w.close()
        self.m.close()
        self.site.close()
        self.tmp.cleanup()

    def spin(self, test, timeout=15):
        end = time.time() + timeout
        while not test():
            app.processEvents()
            self.assertLess(time.time(), end, "timed out")
            time.sleep(0.01)

    def test_add_dialog_probes_and_downloads(self):
        d = dialogs.AddDialog(self.w, self.m, self.site.url + "/report.pdf")
        self.spin(lambda: d.name.text())
        self.assertEqual((d.name.text(), d.category.currentText()), ("report.pdf", "Documents"))
        self.assertIn("can be paused", d.info.text())
        d.go.click()
        self.spin(lambda: d.made.status == "done")
        self.assertTrue(d.made.path.endswith("/dl/Documents/report.pdf"))

    def test_browser_request_and_selection_survive_refresh(self):
        self.site.rate = 300_000
        self.bridge.request.emit("add", {"url": self.site.url + "/a.zip", "cookies": "k=v"})
        self.spin(lambda: self.w.model.rowCount() == 1)
        self.w.list.setCurrentIndex(self.w.model.index(0))
        first = self.w.current()
        self.assertEqual(first.cookies, "k=v")
        self.m.add(self.site.url + "/b.zip", start=False)
        self.w.refresh()
        self.assertEqual(self.w.model.rowCount(), 2)
        self.assertIs(self.w.current(), first)
        self.w.pause()
        self.spin(lambda: first.status == "paused")
        self.w.resume()
        self.assertEqual(first.status, "active")

    def test_batch_goes_to_queue(self):
        d = dialogs.BatchDialog(self.w, self.m, self.site.url + "/p[1-3].jpg")
        d.picker.list.item(1).setCheckState(Qt.Unchecked)
        d.go.click()
        self.spin(lambda: [x.status for x in self.m.items.values()] == ["done", "done"])

    def test_queue_rename_and_delete_move_downloads(self):
        a = self.m.add(self.site.url + "/a", start=False, queue="Overnight")
        d = dialogs.QueueDialog(self.w, self.m, "Overnight")
        d.name.setText("Late")
        d.sched.setChecked(True)
        d._save()
        self.assertEqual((a.queue, self.m.queue("Late")["scheduled"]), ("Late", True))
        d = dialogs.QueueDialog(self.w, self.m, "Late")
        d._delete()
        d._save()
        self.assertEqual((a.queue, len(self.m.queues)), ("Main", 1))

    def test_settings_round_trip(self):
        before = dict(self.m.settings)
        d = dialogs.SettingsDialog(self.w, self.m, "t", Path("."))
        d._save()
        self.assertEqual(before, self.m.settings)

    def test_grabber(self):
        self.site.routes = {"/": (b'<a href="x.pdf">1</a><a href="y.zip">2</a>', "text/html")}
        d = dialogs.GrabberDialog(self.w, self.m, self.site.url)
        d.scan.click()
        self.spin(lambda: d.status.text() == "Found 2 files")
        self.assertEqual(len(d.picker.chosen()), 2)
        d.done(0)


if __name__ == "__main__":
    unittest.main()

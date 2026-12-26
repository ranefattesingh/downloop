"""Drives the interface in Firefox. Usage: python3 e2e/ui.py [folder for screenshots]"""
import sys, tempfile, time
from pathlib import Path
from common import App, Firefox, SHA, Site, stop, until
import hashlib

shots = Path(sys.argv[1]) if len(sys.argv) > 1 else None
site = Site()
site.routes = {"/pages/": (b'<a href="a.pdf">a</a><a href="b.zip">b</a>', "text/html")}
with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as tmp:
    app = ff = None
    try:
        app = App(tmp, theme="light")
        ff = Firefox(tmp)
        ff("SetWindowRect", {"width": 1120, "height": 785})

        def shot(name):
            if shots:
                shots.mkdir(exist_ok=True)
                ff.shot(shots / f"{name}.png")
        has = lambda s: s in ff.js("return document.body.innerText")
        def button(label, root="document"):
            ok = ff.js(f"const b = [...{root}.querySelectorAll('button')].filter(x => x.textContent.trim() === arguments[0] && x.offsetParent !== null).at(-1); if (b && !b.disabled) {{ b.click(); return true; }}", label)
            assert ok, f"no usable button {label}"
        dlg = "document.querySelector('dialog[open]')"
        def field(label, value):
            assert ff.js("const l = [...document.querySelectorAll('dialog[open] label')].find(x => x.textContent.trim() === arguments[0]); const e = document.getElementById(l.htmlFor); e.value = arguments[1]; e.dispatchEvent(new Event('input')); e.dispatchEvent(new Event('change')); return true;", label, value)
        def add(link, act="Download now"):
            ff.js("const p = document.getElementById('paste'); p.value = arguments[0]; p.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter'}));", link)
            until(lambda: ff.js(f"return /resumed|404/.test({dlg}?.innerText ?? '')"), "the link is checked")
            button(act, dlg)
            until(lambda: not ff.js(f"return !!{dlg}"), "the dialog closes")

        ff.go(app.url)
        until(lambda: has("No downloads here yet"), "the window draws")
        shot("empty")
        add(site.url + "/manual.pdf")
        file = Path(tmp, "dl/Documents/manual.pdf")
        until(file.exists, "the file arrives")
        assert hashlib.sha256(file.read_bytes()).hexdigest() == SHA
        site.rate = 60_000
        add(site.url + "/concert.flac")
        until(lambda: has("8 connections"), "segments run")
        button("Pause")
        until(lambda: has("Paused · "), "pause works")
        add(site.url + "/missing")
        until(lambda: has("not found on the server"), "errors are shown")
        add(site.url + "/lecture.mp4", "Add to queue")
        add(site.url + "/distro-image.iso")
        time.sleep(3)
        shot("main")
        print("add, checksum, pause, error and queue: ok")

        ff.js("document.getElementById('list').focus()")
        ff.js("[...document.querySelectorAll('.row')].find(r => r.innerText.includes('concert')).click()")
        button("Start")
        until(lambda: ff.js("return document.getElementById('detail').innerText.includes('connections')"), "resume works")
        button("Remove")
        button("Remove", dlg)
        until(lambda: not has("concert.flac"), "remove works")
        print("resume and remove: ok")

        ff.js("document.getElementById('new').click()"); button("Many links…")
        ff.js("const t = document.querySelector('dialog textarea'); t.value = arguments[0]; t.dispatchEvent(new Event('input'));", site.url + "/p[01-12].jpg")
        until(lambda: has("12 links"), "patterns expand")
        shot("batch")
        ff.js("document.querySelector('dialog').close()")

        ff.js("document.getElementById('new').click()"); button("Files from a site…")
        field("Start page", site.url + "/pages/")
        button("Look for files", dlg)
        until(lambda: has("Found 2 files"), "the grabber finds files")
        shot("grab")
        ff.js("document.querySelector('dialog').close()")
        print("many links and site files: ok")

        button("Queues")
        field("Name", "Evening")
        shot("queues")
        button("Save", dlg)
        until(lambda: ff.js("return document.getElementById('side').innerText.includes('Evening')"), "queues are renamed")
        button("Limit speed")
        until(lambda: ff.js(f"return !!{dlg}"), "settings open")
        field("Speed limit when on, KB/s", "500")
        shot("settings")
        for tab in ("Folders", "Browser", "General"):
            button(tab, dlg)
            shot(tab.lower())
        field("Appearance", "dark")
        button("Save", dlg)
        until(lambda: ff.js("return document.documentElement.dataset.theme === 'dark'"), "the theme changes")
        button("Limit speed")
        until(lambda: has("limited to 500 KB/s"), "the limit is on")
        ff.js("[...document.querySelectorAll('.row')].find(r => r.innerText.includes('distro')).click()")
        time.sleep(1)
        shot("dark")
        until(lambda: ff.js("return document.documentElement.scrollWidth <= innerWidth"), "nothing overflows")
        print("queues, settings, limit and theme: ok\nPASS")
    finally:
        stop(ff and ff.proc, app and app.proc)

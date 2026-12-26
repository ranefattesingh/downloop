"""Drives the interface in Firefox. Usage: python3 e2e/ui.py [folder for screenshots]"""
import json, sys, tempfile, time
from pathlib import Path
from common import App, Firefox, SHA, Site, stop, until
import hashlib

shots = Path(sys.argv[1]) if len(sys.argv) > 1 else None
site = Site()
site.routes = {"/pages/": (b'<a href="a.pdf">a</a><a href="b.zip">b</a>', "text/html")}
with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as tmp:
    app = ff = None
    try:
        app = App(tmp, theme="light", clipboard=True)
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

        spot = ff.js("const r = [...document.querySelectorAll('.row')].find(r => r.innerText.includes('distro')).getBoundingClientRect(); return [Math.round(r.x + 200), Math.round(r.y + 20)]")
        def press(button, x, y, hold=0):
            ff("PerformActions", {"actions": [{"type": "pointer", "id": "mouse", "parameters": {"pointerType": "mouse"}, "actions": [
                {"type": "pointerMove", "x": x, "y": y}, {"type": "pointerDown", "button": button}, {"type": "pause", "duration": hold}, {"type": "pointerUp", "button": button}]}]})
        menu = lambda: ff.js("return document.getElementById('menu').matches(':popover-open')")
        press(2, *spot, 300)
        time.sleep(1.5)  # the list is drawn again meanwhile
        assert menu(), "the menu of a running download stays open after the button is let go"
        shot("menu")
        press(0, spot[0] - 150, spot[1])
        until(lambda: not menu(), "a click elsewhere closes the menu")
        press(2, *spot)
        ff("PerformActions", {"actions": [{"type": "key", "id": "keys", "actions": [{"type": "keyDown", "value": "\ue00c"}, {"type": "keyUp", "value": "\ue00c"}]}]})
        until(lambda: not menu(), "Escape closes the menu")
        press(2, *spot)
        press(0, *ff.js("const r = [...document.querySelectorAll('#menu button')].find(b => b.textContent === 'Pause').getBoundingClientRect(); return [Math.round(r.x + 20), Math.round(r.y + 10)]"))
        until(lambda: not menu() and ff.js("return [...document.querySelectorAll('.row')].find(r => r.innerText.includes('distro')).innerText.includes('Paused')"), "the menu pauses the download")
        ff.js("[...document.querySelectorAll('.row')].find(r => r.innerText.includes('distro')).click()")
        button("Start")
        print("right-click menu: ok")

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

        closed = lambda: until(lambda: not ff.js(f"return !!{dlg}"), "the dialog closes")
        title = lambda: ff.js(f"return {dlg}?.querySelector('h1').textContent")
        time.sleep(1.2)  # the clipboard watcher has seen what was there before
        app.copy("see https://youtu.be/abc for the lesson")
        until(lambda: title() == "Video from a page" and has("360p"), "a copied YouTube link is offered")
        field("Subtitles", "fr")
        assert ff.js(f"return [...{dlg}.querySelectorAll('option')].map(o => o.textContent).filter(t => /French|English|German/.test(t)).join()") == "French,English (automatic)"
        shot("video")
        button("Download", dlg); closed()
        until(Path(tmp, "dl/Video/One lesson.mp4").exists, "the video arrives")
        until(Path(tmp, "dl/Video/One lesson.fr.srt").exists, "its subtitles arrive")
        app.copy("https://youtu.be/abc and https://example.org/page")  # known, and not a file
        app.copy(site.url + "/copied.zip")
        until(lambda: title() == "Add download" and ff.js(f"return {dlg}.querySelector('input').value.endsWith('copied.zip')"), "a copied file link is offered")
        ff.js(f"{dlg}.close()")
        app.copy("https://www.youtube.com/watch?v=v1&list=PL1")
        until(lambda: has("part of a playlist"), "a video in a playlist offers the list")
        button("Get the whole playlist…", dlg)
        until(lambda: has("4 of 4 selected"), "the playlist is read")
        assert has("1 private or deleted") and has("Harvest <b>") and not has("Garden-Spring/")
        ff.js(f"{dlg}.querySelectorAll('.pick input')[1].click()")
        until(lambda: has("Download 3 videos"), "the count follows the ticks")
        field("Quality", "q:720")
        shot("playlist")
        button("Download 3 videos", dlg); closed()
        folder = Path(tmp, "dl/Video/Garden-Spring")
        until(lambda: folder.exists() and sorted(p.name for p in folder.iterdir()) == ["1 Sowing.mp4", "3 Sowing.mp4", "4 Harvest _b_.mp4"], "the chosen videos arrive in one folder")
        assert json.loads((folder / "1 Sowing.mp4").read_text()) == {"link": "https://www.youtube.com/watch?v=v1", "format": "bv*[height<=?720]+ba/b[height<=?720]/bv*+ba/b"}
        ff.js("const p = document.getElementById('paste'); p.value = 'https://www.youtube.com/playlist?list=PL1'; p.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter'}));")
        until(lambda: has("1 of 4 selected") and has("already in your list"), "videos already listed are left out")
        ff.js(f"{dlg}.close()")
        print("copied links, video and playlist: ok")

        # A dropped .torrent file lists its files. Nothing is downloaded, so no other computer is asked.
        pieces = b"x" * 20
        raw = b"d4:infod5:filesl" + b"".join(b"d6:lengthi%de4:pathl%d:%see" % (n, len(p), p) for n, p in ((9000, b"notes.txt"), (5000, b"film <b>.mkv"))) \
            + b"e4:name6:Parcel12:piece lengthi16384e6:pieces20:" + pieces + b"ee"
        ff.js("""const d = new DataTransfer(); d.items.add(new File([Uint8Array.from(arguments[0])], 'a.torrent'));
            document.body.dispatchEvent(new DragEvent('drop', {dataTransfer: d, bubbles: true, cancelable: true}));""", list(raw))
        until(lambda: has("Parcel · 2 of 2 files") and has("film <b>.mkv"), "a dropped torrent lists its files")
        ff.js(f"{dlg}.querySelectorAll('.pick input')[0].click()")
        until(lambda: has("Parcel · 1 of 2 files"), "files can be left out")
        shot("torrent")
        button("Cancel", dlg); closed()  # adding it would start it, and ask the public network
        print("torrent: ok")

        button("Queues")
        field("Name", "Evening")
        shot("queues")
        button("Save", dlg)
        until(lambda: ff.js("return document.getElementById('side').innerText.includes('Evening')"), "queues are renamed")
        button("Limit speed")
        until(lambda: ff.js(f"return !!{dlg}"), "settings open")
        field("Speed limit when on, KB/s", "500")
        shot("settings")
        for tab in ("Folders", "Torrents", "Browser", "General"):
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

"""Real Firefox or Chrome with the extension, paired with the real program."""
import hashlib, json, shutil, subprocess, sys, tempfile, time
from pathlib import Path
from urllib.parse import unquote
from common import App, SHA, Site, browser, stop, until

# Firefox bars automation from extension pages, so a copy of the options page fills in its own form
# and reports to the test site.
DRIVER = """
setTimeout(() => {
  $("token").value = TOKEN; $("port").value = PORT; $("save").click();
  setInterval(async () => {
    const media = Object.values(await api.storage.session.get(null)).flat().map((m) => m.url);
    fetch("SITE/report?" + encodeURIComponent($("state").textContent + " | " + media.join(" ")));
  }, 200);
}, 500);
"""
site = Site()
site.routes = {"/start": (b"start", "text/plain"), "/report": (b"", "text/plain"), "/song.mp3": (b"\0" * 400_000, "audio/mpeg"),
               "/watch": (b'<body style="margin:0"><video src="/clip.webm" style="width:600px;height:340px;background:#000"></video>', "text/html"),
               "/": (b'<a id=z href="/photos.zip">zip</a><audio src="/song.mp3" preload=auto></audio>', "text/html")}
site.routes |= {"/unknown": (b"""<title>Plain page</title><body style="margin:0"><video style="width:600px;height:340px;background:#000"></video><script>
    onload = () => { document.querySelector('video').src = URL.createObjectURL(new MediaSource());
      fetch('/hls/broken/unknown.m3u8').then(() => fetch('/hls/master.m3u8?key=1')); }</script>""", "text/html"),
    "/hls/broken/unknown.m3u8": (b"#EXTM3U", "application/vnd.apple.mpegurl"), "/hls/master.m3u8": (b"#EXTM3U", "application/vnd.apple.mpegurl")}
site.names = {"/zip/refs/heads/main": "attachment; filename=project-main.zip"}
with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as tmp:
    app = ff = None
    try:
        kept = Path(tmp, "browser")
        kept.mkdir()
        app = App(tmp, askBrowser=False)
        ff = browser(tmp, downloads=kept, youtube=site)
        ext = Path(tmp, "extension")
        shutil.copytree(app.home / "extension", ext)  # the copy the program unpacked
        with open(ext / "options.js", "a") as f:
            f.write(DRIVER.replace("TOKEN", json.dumps(app.token)).replace("PORT", str(app.api)).replace("SITE", site.url))
        ff.go(site.url + "/start")  # Firefox would open the options page in a blank tab, and the test needs both
        ff.install(ext)

        def report():
            last = [p for p, _ in list(site.log) if p.startswith("/report?")][-1:]
            return unquote(last[0].split("?", 1)[1]) if last else ""
        until(lambda: report().startswith("Connected"), "pairing through the options page")
        print("paired:", report().split(" | ")[0])
        ff.go(site.url + "/")
        ff.js("document.cookie = 'who=me'; document.getElementById('z').click()")
        out = Path(tmp, "dl/Archives/photos.zip")
        until(out.exists, "the program downloads the caught link")
        assert hashlib.sha256(out.read_bytes()).hexdigest() == SHA
        assert any(h.get("Cookie") == "who=me" and "Downloop" not in h["User-Agent"] and h.get("Referer") == site.url + "/" and "Range" in h
                   for p, h in site.log if p == "/photos.zip"), "cookie, referrer and agent are passed"
        until(lambda: not list(kept.iterdir()), "the browser's own copy is gone")
        until(lambda: "song.mp3" in report(), "audio on the page is noticed")
        # A link whose address does not show the type, such as GitHub's "Download ZIP".
        ff.go(site.url + "/")  # with a real click: Chrome stops a page that starts several downloads by itself
        ff.js("const z = document.getElementById('z'); z.href = '/zip/refs/heads/main'; z.style.cssText = 'position:fixed;left:0;top:0;width:200px;height:100px'")
        ff.mouse(0, 50, 50)
        until(Path(tmp, "dl/Archives/project-main.zip").exists, "a file named only by the server is caught")
        until(lambda: not list(kept.iterdir()), "the browser's copy of it is gone")
        print("download caught and verified, browser copy removed, audio noticed")
        subprocess.run([app.exe, site.url + "/second.zip"], env=app.env, check=True, timeout=10)
        until(Path(tmp, "dl/Archives/second.zip").exists, "a second `downloop <link>` hands over its link")

        ff.go(ff.youtube_url + "/watch?v=v1&list=PL1")
        until(lambda: ff.js("return document.documentElement.lastElementChild.tagName === 'DIV'"), "the button appears on the video")
        if len(sys.argv) > 1:
            ff.shot(Path(sys.argv[1], "button.png"))
        ff.js("document.documentElement.lastElementChild.click()")  # a page cannot press it
        ff.mouse(0, 190, 28)  # the second part, "Whole playlist"
        time.sleep(1)
        ff.go(app.url)
        until(lambda: "4 of 4 selected" in ff.js("return document.body.innerText"), "the playlist button opens the playlist")
        assert ff.js("return document.querySelectorAll('dialog').length") == 1
        print("button on a video hands over the playlist")
        ff.go(site.url + "/unknown")
        until(lambda: "master.m3u8" in report() and ff.js("return document.documentElement.lastElementChild.tagName === 'DIV'"), "the button appears on a site yt-dlp does not know")
        ff.mouse(0, 80, 28)
        time.sleep(1)
        ff.go(app.url)
        until(lambda: "Plain page" in ff.js("return document.querySelector('dialog')?.innerText ?? ''") and "360p" in ff.js("return document.body.innerText"), "the stream it played is offered")
        if len(sys.argv) > 1:
            ff.shot(Path(sys.argv[1], "stream.png"))
        ff.js("[...document.querySelectorAll('dialog button')].find(b => b.textContent === 'Download').click()")
        saved = Path(tmp, "dl/Video/Plain page.mp4")
        until(saved.exists, "the stream is saved under the name of the page")
        assert json.loads(saved.read_text())["link"] == site.url + "/hls/master.m3u8?key=1"
        print("unknown site: the stream it played is downloaded")
        app.proc.terminate()
        assert app.proc.wait(20) == 0, "the program ends cleanly"
        ff.go(site.url + "/")
        ff.js("document.getElementById('z').click()")
        until(lambda: any(p.stat().st_size == 6_000_000 for p in kept.iterdir()), "the browser keeps downloads when the program is closed")
        print("second launch hands over; closed program leaves the browser alone\nPASS")
    finally:
        stop(ff and ff.proc, app and app.proc)

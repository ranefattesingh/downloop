"""Draws the PNG icons from icon.svg with Firefox. Usage: python3 scripts/icons/draw.py"""
import base64, sys, tempfile
from pathlib import Path

root = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(root / "e2e"))
from common import Firefox, stop

svg = (root / "scripts/icons/icon.svg").read_text()
# At the smallest size land and thin edges are only noise.
plain = svg.replace('id="land"', 'display="none"').replace('stroke-width="38"', 'stroke-width="50"').replace("#ff7a1f", "#ffb03a")
sizes = {"cmd/lanehaul/icon.png": 256, "extension/icons/128.png": 128, "extension/icons/48.png": 48, "extension/icons/16.png": 16}
draw = """const [svg, size, done] = arguments; const i = new Image();
i.onload = () => { const c = document.createElement('canvas'); c.width = c.height = size;
  c.getContext('2d').drawImage(i, 0, 0, size, size); done(c.toDataURL()); };
i.src = 'data:image/svg+xml,' + encodeURIComponent(svg.replace('<svg ', `<svg width="${size}" height="${size}" `));"""
with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as tmp:
    ff = Firefox(tmp)
    try:
        for name, size in sizes.items():
            url = ff("ExecuteAsyncScript", {"script": draw, "args": [plain if size < 32 else svg, size]})
            url = url["value"] if isinstance(url, dict) else url
            (root / name).write_bytes(base64.b64decode(url.split(",")[1]))
    finally:
        stop(ff.proc)

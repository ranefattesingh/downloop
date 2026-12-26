// Puts a small download button on videos, and on YouTube playlists.
(() => {
  const api = globalThis.browser ?? chrome;
  let conf = { token: "", button: true, skipSites: [] }, closed = "", box, row, shownFor = "";

  const load = () => api.storage.local.get(conf).then((c) => { conf = c; look(); });
  api.storage.onChanged.addListener(load);

  // What this page offers: [label, message] for each button.
  function offers(video) {
    const u = new URL(location.href), list = u.searchParams.get("list");
    const youtube = /(^|\.)youtube\.com$/.test(u.hostname);
    if (youtube && u.pathname === "/playlist" && list) return [["Download playlist", { do: "media", playlist: true }]];
    if (!video) return [];
    const direct = !youtube && /^https?:/.test(video.currentSrc) && !/\.(m3u8|mpd)(\?|$)/.test(video.currentSrc);
    const out = [["Download video", direct ? { do: "add", url: video.currentSrc } : { do: "media" }]];
    if (youtube && u.pathname === "/watch" && list && !list.startsWith("RD")) out.push(["Whole playlist", { do: "media", playlist: true }]);
    return out;
  }

  function biggestVideo() {
    let best = null, area = 0;
    for (const v of document.querySelectorAll("video")) {
      const r = v.getBoundingClientRect(), size = r.width * r.height;
      if (r.width < 260 || r.height < 140 || r.bottom < 40 || r.top > innerHeight - 40 || size <= area) continue;
      if (!v.currentSrc && !v.srcObject) continue;
      best = v; area = size;
    }
    return best;
  }

  function build() {
    box = document.createElement("div");
    const root = box.attachShadow({ mode: "closed" }), style = document.createElement("style");
    box.style.cssText = "all:initial;position:fixed;z-index:2147483647;";
    style.textContent = `div{display:flex;background:#0b7a6f;border-radius:6px;overflow:hidden;box-shadow:0 1px 6px #0006}
      button{all:unset;color:#fff;font:600 13px/1 system-ui,sans-serif;padding:9px 12px;cursor:pointer;white-space:nowrap}
      button+button{border-left:1px solid #ffffff40} button:hover{background:#08635a} button:focus-visible{outline:2px solid #fff;outline-offset:-4px}`;
    row = document.createElement("div");
    root.append(style, row);
  }

  function button(label, run, title = "") {
    const b = document.createElement("button");
    b.textContent = label;
    b.title = title;
    b.addEventListener("click", (e) => {
      e.stopPropagation();
      if (e.isTrusted) run(b); // a page cannot press it
    });
    return b;
  }

  async function press(b, message) {
    const label = b.textContent;
    let said = "Sent to Lanehaul";
    try {
      const { error } = await api.runtime.sendMessage({ url: location.href, referer: location.href, ...message });
      if (error) said = error;
    } catch { said = "Reload the page first"; }
    b.textContent = said;
    setTimeout(() => { b.textContent = label; }, 3000);
  }

  function look() {
    const video = biggestVideo();
    const list = conf.token && conf.button && !conf.skipSites.includes(location.hostname) && closed !== location.href && !document.fullscreenElement ? offers(video) : [];
    if (!list.length) { box?.remove(); shownFor = ""; return; }
    if (!box) build();
    const key = JSON.stringify(list);
    if (key !== shownFor) {
      shownFor = key;
      row.replaceChildren(...list.map(([label, message]) => button(label, (b) => press(b, message), "Download with Lanehaul")),
        button("×", () => { closed = location.href; look(); }, "Hide on this page"));
    }
    if (!box.isConnected) document.documentElement.append(box);
    const r = video?.getBoundingClientRect();
    box.style.left = r ? `${Math.max(8, r.left + 12)}px` : "auto";
    box.style.top = r ? `${Math.max(8, r.top + 12)}px` : "auto";
    box.style.right = r ? "auto" : "24px";
    box.style.bottom = r ? "auto" : "24px";
  }

  load();
  setInterval(() => { if (!document.hidden) look(); }, 1000); // sites such as YouTube change pages without loading
  addEventListener("scroll", () => { if (box?.isConnected) look(); }, { passive: true, capture: true });
})();

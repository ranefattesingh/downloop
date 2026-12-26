// Works as a Chromium service worker and as a Firefox event page.
const api = globalThis.browser ?? chrome;
const DEFAULTS = { token: "", port: 47615, catch: true, skipSites: [] };
const posted = new Map(); // address -> time; downloads made by a form cannot be repeated by Downloop

const named = new Map(); // address -> file name from the server; Chrome does not know it yet when a download starts

const settings = () => api.storage.local.get(DEFAULTS);

async function call(action, payload) {
  const { token, port } = await settings();
  if (!token) throw new Error("Not paired yet");
  const answer = await fetch(`http://127.0.0.1:${port}/v1/${action}`, {
    method: payload ? "POST" : "GET",
    headers: { "X-Downloop-Token": token, "Content-Type": "application/json" },
    body: payload && JSON.stringify(payload),
    signal: AbortSignal.timeout(4000),
  });
  if (answer.status === 403) throw new Error("Wrong pairing code");
  const body = await answer.json();
  if (!answer.ok) throw new Error(body.error);
  return body;
}

async function cookiesFor(url) {
  try {
    return (await api.cookies.getAll({ url })).map((c) => `${c.name}=${c.value}`).join("; ");
  } catch {
    return "";
  }
}

async function send(action, url, referer = "", filename = "", more = {}) {
  return call(action, { url, referer, filename, ...more, cookies: await cookiesFor(url), user_agent: navigator.userAgent });
}

function flag(text, color = "#B5382B") {
  api.action.setBadgeBackgroundColor({ color });
  api.action.setBadgeText({ text });
  setTimeout(() => api.action.setBadgeText({ text: "" }), 4000);
}

function serverName(disposition) {
  const coded = /filename\*\s*=\s*UTF-8'[^']*'([^;\s]+)/i.exec(disposition)?.[1];
  if (coded) try { return decodeURIComponent(coded); } catch { /* use the plain one */ }
  const plain = /filename\s*=\s*(?:"([^"]*)"|([^;]+))/i.exec(disposition);
  return (plain?.[1] ?? plain?.[2] ?? "").trim();
}

const hostOf = (url) => { try { return new URL(url).hostname; } catch { return ""; } };

// --- catching downloads ---------------------------------------------------------------------
api.downloads.onCreated.addListener(async (item) => {
  const url = item.finalUrl || item.url;
  if (item.state && item.state !== "in_progress") return;
  if (!/^https?:/.test(url) || item.byExtensionId || item.incognito) return;
  if (Date.now() - Date.parse(item.startTime) > 60000) return;
  const conf = await settings();
  const page = item.referrer || "";
  if (!conf.catch || !conf.token || posted.has(url) || posted.has(item.url)) return;
  if (conf.skipSites.includes(hostOf(page)) || conf.skipSites.includes(hostOf(url))) return;
  try {
    const app = await call("ping"); // when Downloop is closed the browser keeps the download
    const name = (item.filename || named.get(url.split("#")[0]) || "").split(/[\\/]/).pop() || decodeURIComponent(new URL(url).pathname.split("/").pop());
    const ext = name.includes(".") ? name.split(".").pop().toLowerCase() : "";
    const size = item.totalBytes > 0 ? item.totalBytes : item.fileSize;
    if (!app.exts.includes(ext) || (ext !== "torrent" && size > 0 && size < app.min_kb * 1024)) return;
    await api.downloads.pause(item.id).catch(() => {});
    try {
      await send("add", url, page, name);
    } catch (e) {
      await api.downloads.resume(item.id).catch(() => {});
      throw e;
    }
    await api.downloads.cancel(item.id).catch(() => {});
    await api.downloads.erase({ id: item.id });
  } catch {
    flag("!");
  }
});

api.webRequest.onBeforeRequest.addListener((d) => {
  if (d.method !== "POST") return;
  posted.set(d.url, Date.now());
  for (const [u, t] of posted) if (Date.now() - t > 60000) posted.delete(u);
}, { urls: ["http://*/*", "https://*/*"], types: ["main_frame", "sub_frame"] });

// --- media seen on a page ---------------------------------------------------------------------
const mediaKey = (tab) => `media-${tab}`;
let chain = Promise.resolve(); // one storage change at a time

api.webRequest.onHeadersReceived.addListener((d) => {
  if (d.statusCode >= 400) return;
  const head = (n) => d.responseHeaders.find((h) => h.name.toLowerCase() === n)?.value ?? "";
  const name = serverName(head("content-disposition"));
  if (name) {
    named.delete(d.url);
    named.set(d.url, name);
    if (named.size > 50) named.delete(named.keys().next().value);
  }
  if (d.tabId < 0) return;
  const type = head("content-type").toLowerCase();
  const path = new URL(d.url).pathname.toLowerCase();
  const playlist = /mpegurl|dash\+xml/.test(type) || /\.(m3u8|mpd)$/.test(path);
  const file = /^(video|audio)\//.test(type) && !/\.(ts|m4s|aac)$/.test(path) && !type.includes("mp2t");
  if (!playlist && !file) return;
  const size = Number(head("content-range").split("/")[1] || head("content-length")) || 0;
  if (file && !playlist && size && size < 200000) return;
  chain = chain.then(async () => {
    const key = mediaKey(d.tabId);
    const list = (await api.storage.session.get(key))[key] ?? [];
    if (list.some((m) => m.url === d.url)) return;
    list.push({ url: d.url, playlist, size, type: type.split(";")[0] });
    await api.storage.session.set({ [key]: list.slice(-20) });
    api.action.setBadgeBackgroundColor({ color: "#0B7A6F", tabId: d.tabId });
    api.action.setBadgeText({ text: String(Math.min(list.length, 20)), tabId: d.tabId });
  }).catch(() => {});
}, { urls: ["http://*/*", "https://*/*"] }, ["responseHeaders"]);

// The page of a tab, with what it played: Downloop offers that when it cannot read the page itself.
async function sendPage(tab, url, referer) {
  const key = mediaKey(tab.id), seen = (await api.storage.session.get(key))[key] ?? [];
  const best = [...seen.filter((m) => m.playlist), ...seen.filter((m) => !m.playlist).sort((a, b) => b.size - a.size)];
  return send("media", url, referer, tab.title ?? "", { streams: best.map((m) => m.url) });
}

api.tabs.onUpdated.addListener((id, change) => {
  if (change.status === "loading" && change.url) api.storage.session.remove(mediaKey(id));
});
api.tabs.onRemoved.addListener((id) => api.storage.session.remove(mediaKey(id)));

// --- menus --------------------------------------------------------------------------------------
api.runtime.onInstalled.addListener(({ reason }) => {
  api.contextMenus.removeAll(() => {
    api.contextMenus.create({ id: "link", title: "Download with Downloop", contexts: ["link", "image", "video", "audio"] });
    api.contextMenus.create({ id: "all", title: "Download all links with Downloop…", contexts: ["page", "selection"] });
    api.contextMenus.create({ id: "page", title: "Find video on this page with Downloop…", contexts: ["page", "video"] });
  });
  if (reason === "install") api.runtime.openOptionsPage();
});

async function allLinks(tab) {
  const [{ result }] = await api.scripting.executeScript({
    target: { tabId: tab.id },
    func: () => {
      const picked = getSelection();
      const some = picked && !picked.isCollapsed;
      return [...new Set([...document.querySelectorAll("a[href]")]
        .filter((a) => !some || picked.containsNode(a, true))
        .map((a) => a.href.split("#")[0]).filter((u) => /^(https?|ftps?|magnet):/.test(u)))];
    },
  });
  if (!result.length) throw new Error("No links on this page");
  return call("batch", { urls: result, referer: tab.url, cookies: await cookiesFor(tab.url), user_agent: navigator.userAgent });
}

api.contextMenus.onClicked.addListener((info, tab) => {
  const work = info.menuItemId === "link" ? send("add", info.linkUrl || info.srcUrl, tab.url)
    : info.menuItemId === "all" ? allLinks(tab) : sendPage(tab, tab.url, tab.url);
  work.catch(() => flag("!"));
});

// --- popup ----------------------------------------------------------------------------------------
api.runtime.onMessage.addListener((msg, sender, reply) => {
  // the button on a page runs next to code of that page, so it may only offer that page's video
  const own = sender.url?.startsWith(api.runtime.getURL(""));
  if (!own && !["media", "add"].includes(msg.do)) return;
  const run = {
    ping: () => call("ping"),
    media: () => (msg.playlist !== true && (msg.tab || !own) ? sendPage(own ? msg.tab : sender.tab, msg.url, msg.referer)
      : send("media", msg.url, msg.referer, "", { playlist: msg.playlist === true })),
    add: () => send("add", msg.url, msg.referer),
    all: () => allLinks(msg.tab),
    show: () => call("show", {}),
  }[msg.do];
  run().then((value) => reply({ value }), (e) => reply({ error: e.name === "Error" ? e.message : "Downloop is not running" }));
  return true;
});

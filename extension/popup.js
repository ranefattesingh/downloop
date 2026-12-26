const api = globalThis.browser ?? chrome;
const $ = (id) => document.getElementById(id);

function say(text, bad = false) {
  $("state").textContent = text;
  $("state").className = bad ? "bad" : "muted";
}

async function ask(message, close = true) {
  const { error, value } = await api.runtime.sendMessage(message);
  if (error) say(error, true);
  else if (close) window.close();
  return value;
}

(async () => {
  const [tab] = await api.tabs.query({ active: true, currentWindow: true });
  const conf = await api.storage.local.get({ catch: true, button: true, skipSites: [] });
  const web = /^https?:/.test(tab?.url ?? "");
  const host = web ? new URL(tab.url).hostname : "";
  $("host").textContent = host;
  $("site").closest("label").hidden = !web;
  $("page").disabled = $("all").disabled = !web;
  $("catch").checked = conf.catch;
  $("site").checked = conf.skipSites.includes(host);
  $("catch").onchange = () => api.storage.local.set({ catch: $("catch").checked });
  $("button").checked = conf.button;
  $("button").onchange = () => api.storage.local.set({ button: $("button").checked });
  $("site").onchange = () => api.storage.local.set({
    skipSites: $("site").checked ? [...conf.skipSites, host] : conf.skipSites.filter((h) => h !== host),
  });
  $("page").onclick = () => ask({ do: "media", url: tab.url, referer: tab.url, tab: { id: tab.id, title: tab.title } });
  $("all").onclick = () => ask({ do: "all", tab: { id: tab.id, url: tab.url } });
  $("options").onclick = () => { api.runtime.openOptionsPage(); window.close(); };

  const key = `media-${tab?.id}`;
  const found = (await api.storage.session.get(key))[key] ?? [];
  $("media").hidden = !found.length;
  for (const m of found) {
    const b = document.createElement("button");
    const name = decodeURIComponent(new URL(m.url).pathname.split("/").pop()) || m.type;
    b.textContent = `${m.playlist ? "Stream" : "File"}: ${name}${m.size && !m.playlist ? ` (${(m.size / 1e6).toFixed(1)} MB)` : ""}`;
    b.title = m.url;
    b.onclick = () => ask({ do: m.playlist ? "media" : "add", url: m.url, referer: tab.url });
    const li = document.createElement("li");
    li.append(b);
    $("list").append(li);
  }
  const app = await ask({ do: "ping" }, false);
  if (app) say(`Connected to Downloop ${app.version}`);
})();

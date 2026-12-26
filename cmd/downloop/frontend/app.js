import { Call } from "/wails/runtime.js";

const call = (name, ...args) => Call.ByName("main.App." + name, ...args);
const $ = (id) => document.getElementById(id);
const why = (e) => {
  const text = String(e?.message ?? e);
  try { return JSON.parse(text).message ?? text; } catch { return text; }
};

const ICONS = {
  add: "M12 5v14M5 12h14", start: "M8 5.5v13l10-6.5z", pause: "M8.5 6v12M15.5 6v12",
  remove: "M5 7h14M10 7V4.5h4V7M7 7l1 12.5h8L17 7", clock: "M12 4a8 8 0 1 0 0 16 8 8 0 0 0 0-16M12 7.5V12l3 2",
  gear: "M12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6M12 3v3M12 18v3M3 12h3M18 12h3M5.6 5.6l2.2 2.2M16.2 16.2l2.2 2.2M18.4 5.6l-2.2 2.2M7.8 16.2l-2.2 2.2",
  lines: "M5 7h14M5 12h14M5 17h9", file: "M7 4h7l4 4v12H7zM14 4v4h4", check: "M5 12.5l4.5 4.5L19 7.5", alert: "M12 5v9M12 18v.5",
  gauge: "M5 17a8 8 0 1 1 14 0M12 14l4-5", down: "M12 4v11M7.5 11l4.5 4.5L16.5 11M5 20h14",
  Archives: "M5 8h14v11H5zM4 5h16v3H4zM10 12h4", Music: "M9 17V6l9-2v11M7 15a2 2 0 1 0 0 4 2 2 0 0 0 0-4M16 13a2 2 0 1 0 0 4 2 2 0 0 0 0-4",
  Video: "M4 6h16v12H4zM10.5 9.5v5l4-2.5z", Pictures: "M4 5h16v14H4zM4 16l5-5 4 4 2-2 5 4", Programs: "M4 5h16v14H4zM4 9h16M8 13l2 2-2 2",
};

function icon(name) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  const path = document.createElementNS(svg.namespaceURI, "path");
  svg.setAttribute("class", "i");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  path.setAttribute("d", ICONS[name] ?? ICONS.file);
  svg.append(path);
  return svg;
}

// h("p", { className: "x", onclick }, "text", node): text is always inserted as text.
function h(tag, props = {}, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (k in el && k !== "list") el[k] = v;
    else if (v !== false && v != null) el.setAttribute(k, v);
  }
  el.append(...kids.flat().filter((k) => k != null && k !== false));
  return el;
}

const size = (n) => {
  if (n == null || n < 0) return "Unknown size";
  for (const unit of ["B", "KB", "MB", "GB", "TB"]) {
    if (n < 1000 || unit === "TB") return `${unit === "B" || n >= 100 ? Math.round(n) : n.toFixed(1)} ${unit}`;
    n /= 1000;
  }
};
const span = (s) => {
  s = Math.round(s);
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} min ${String(s % 60).padStart(2, "0")} s`;
  if (s < 172800) return `${Math.floor(s / 3600)} h ${String(Math.floor((s % 3600) / 60)).padStart(2, "0")} min`;
  return `${Math.floor(s / 86400)} days`;
};
const day = new Intl.DateTimeFormat(undefined, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });

// --- state --------------------------------------------------------------------------------------
let state = null, view = "status:all", shown = [], cursor = null, anchor = null;
const picked = new Set(), history = new Map(), rowEls = new Map();
const active = (d) => d.status === "active";

function describe(d) {
  if (active(d)) {
    if (d.phase !== "Downloading") return `${d.phase}…`;
    const got = d.total > 0 ? `${Math.floor((d.received * 100) / d.total)}% · ${size(d.received)} of ${size(d.total)}` : size(d.received);
    return got + (d.workers ? ` · ${d.workers} connection${d.workers === 1 ? "" : "s"}` : "");
  }
  if (d.status === "done") return `${size(d.total)} · ${d.category}${d.note ? ` · ${d.note}` : ""}`;
  if (d.status === "error") return d.error;
  if (d.status === "queued") return `Waiting in ${d.queue}`;
  return "Paused" + (d.received ? ` · ${size(d.received)} of ${size(d.total)}` : "");
}

function matches(d, v) {
  const [kind, key] = [v.slice(0, v.indexOf(":")), v.slice(v.indexOf(":") + 1)];
  if (kind === "category") return d.category === key;
  if (kind === "queue") return d.queue === key && d.status !== "done";
  return key === "all" || d.status === key || (key === "open" && ["active", "paused", "queued"].includes(d.status));
}

// --- drawing ------------------------------------------------------------------------------------
const color = (name) => getComputedStyle(document.documentElement).getPropertyValue(`--${name}`);

function canvas(el) {
  const ratio = devicePixelRatio || 1, w = el.clientWidth, t = el.clientHeight;
  if (el.width !== Math.round(w * ratio)) el.width = Math.round(w * ratio);
  if (el.height !== Math.round(t * ratio)) el.height = Math.round(t * ratio);
  const c = el.getContext("2d");
  c.setTransform(ratio, 0, 0, ratio, 0, 0);
  c.clearRect(0, 0, w, t);
  return [c, w, t];
}

// Every segment is drawn where its bytes belong, so the gaps show what is still missing.
function drawLanes(el, d) {
  const [c, w, t] = canvas(el);
  if (!w) return;
  c.save();
  c.beginPath();
  c.roundRect(0, 0, w, t, Math.min(4, t / 2));
  c.clip();
  c.fillStyle = color("track");
  c.fillRect(0, 0, w, t);
  if (d.total > 0) {
    const main = color({ paused: "amber", error: "red" }[d.status] ?? "accent"), front = color("amber");
    for (const [start, pos, end, busy] of d.lanes.length ? d.lanes : [[0, d.received, d.total, 0]]) {
      const x = (start / d.total) * w, len = ((pos - start) / d.total) * w;
      c.fillStyle = main;
      c.fillRect(x, 0, len, t);
      if (busy && pos < end) {
        c.fillStyle = front;
        c.fillRect(x + len, 0, 2.5, t);
      }
    }
  }
  c.restore();
}

function drawGraph(el, values) {
  const [c, w, t] = canvas(el), top = Math.max(...values) * 1.1 || 1, step = w / 119;
  const at = (i) => [w - (values.length - 1 - i) * step, t - 1 - (values[i] / top) * (t - 18)];
  c.strokeStyle = color("line");
  c.strokeRect(0, t - 0.5, w, 0);
  c.beginPath();
  values.forEach((_, i) => c.lineTo(...at(i)));
  c.strokeStyle = c.fillStyle = color("accent");
  c.lineWidth = 1.6;
  c.stroke();
  c.lineTo(w, t - 1);
  c.lineTo(at(0)[0], t - 1);
  c.globalAlpha = 0.18;
  c.fill();
  c.globalAlpha = 1;
  c.fillStyle = color("muted");
  c.font = "12px system-ui";
  c.fillText(`Peak ${size(Math.max(...values))}/s`, 0, 11);
}

// --- list ---------------------------------------------------------------------------------------
function makeRow(d) {
  const el = h("li", { className: "row", role: "option", id: `d${d.id}` });
  el.name = h("b"); el.rate = h("span", { className: "rate" });
  el.sub = h("span", { className: "sub" }); el.left = h("span", { className: "left" });
  el.bar = h("canvas", { hidden: true });
  el.append(icon("file"), el.name, el.rate, el.sub, el.left, el.bar);
  el.onclick = (e) => choose(d.id, e);
  el.ondblclick = () => activate();
  el.oncontextmenu = (e) => {
    e.preventDefault();
    if (!picked.has(d.id)) choose(d.id, {});
    openMenu(rowMenu(), e.clientX, e.clientY);
  };
  return el;
}

function text(el, value) { if (el.textContent !== value) el.textContent = value; }

function paintRow(el, d) {
  const kind = { error: "alert", done: "check" }[d.status] ?? (d.kind === "media" ? "Video" : d.category);
  if (el.kind !== kind) { el.kind = kind; el.firstChild.replaceWith(icon(kind)); }
  el.dataset.s = d.status;
  el.title = d.error || d.path || d.url;
  el.setAttribute("aria-selected", picked.has(d.id));
  el.classList.toggle("at", cursor === d.id);
  text(el.name, d.filename || d.url);
  text(el.sub, describe(d));
  text(el.rate, active(d) && d.speed ? `${size(d.speed)}/s` : d.status === "done" ? day.format(new Date(d.finished)) : "");
  text(el.left, active(d) && d.speed > 1 && d.total > 0 ? `${span((d.total - d.received) / d.speed)} left` : "");
  const bar = active(d) || (["paused", "error", "queued"].includes(d.status) && d.received > 0);
  el.bar.hidden = !bar;
  if (bar) drawLanes(el.bar, d);
}

function renderList() {
  const find = $("search").value.toLowerCase();
  const by = {
    new: (a, b) => b.id - a.id, name: (a, b) => (a.filename || a.url).localeCompare(b.filename || b.url),
    size: (a, b) => b.total - a.total, order: (a, b) => (a.status === "done") - (b.status === "done") || a.order - b.order,
  }[$("sort").value];
  shown = state.rows.filter((d) => matches(d, view) && `${d.filename} ${d.url}`.toLowerCase().includes(find)).sort(by);
  const ids = new Set(shown.map((d) => d.id));
  for (const id of picked) if (!ids.has(id)) picked.delete(id);
  for (const [id, el] of rowEls) if (!ids.has(id)) { el.remove(); rowEls.delete(id); }
  const list = $("list");
  shown.forEach((d, i) => {
    let el = rowEls.get(d.id);
    if (!el) rowEls.set(d.id, (el = makeRow(d)));
    if (list.children[i] !== el) list.insertBefore(el, list.children[i] ?? null);
    paintRow(el, d);
  });
  $("empty").hidden = shown.length > 0;
  text($("empty"), find ? "Nothing matches your search." : "No downloads here yet. Paste a link above, drop one on this window, or use the browser extension.");
}

function choose(id, e) {
  if (e.shiftKey && anchor != null) {
    const [a, b] = [anchor, id].map((x) => shown.findIndex((d) => d.id === x)).sort((x, y) => x - y);
    picked.clear();
    shown.slice(Math.max(0, a), b + 1).forEach((d) => picked.add(d.id));
  } else {
    if (e.ctrlKey || e.metaKey) picked.has(id) ? picked.delete(id) : picked.add(id);
    else { picked.clear(); picked.add(id); }
    anchor = id;
  }
  cursor = id;
  $("list").setAttribute("aria-activedescendant", `d${id}`);
  render();
}

$("list").onkeydown = (e) => {
  const at = shown.findIndex((d) => d.id === cursor);
  const to = { ArrowDown: at + 1, ArrowUp: at - 1, Home: 0, End: shown.length - 1 }[e.key];
  if (to !== undefined && shown.length) {
    const d = shown[Math.max(0, Math.min(shown.length - 1, to))];
    choose(d.id, { shiftKey: e.shiftKey });
    rowEls.get(d.id).scrollIntoView({ block: "nearest" });
  } else if (e.key === "Enter") activate();
  else if (e.key === " ") toggle();
  else if (e.key === "a" && (e.ctrlKey || e.metaKey)) { shown.forEach((d) => picked.add(d.id)); render(); }
  else return;
  e.preventDefault();
};

// --- commands -----------------------------------------------------------------------------------
const chosen = () => state.rows.filter((d) => picked.has(d.id));
const only = () => (picked.size === 1 ? chosen()[0] : undefined);
const can = {
  start: () => chosen().some((d) => !active(d) && d.status !== "done"),
  pause: () => chosen().some((d) => active(d) || d.status === "queued"),
  remove: () => picked.size > 0, open: () => only()?.status === "done", folder: () => !!only()?.folder,
  restart: () => chosen().some((d) => d.kind !== "torrent" || d.status !== "done"), enqueue: () => chosen().some((d) => ["paused", "error"].includes(d.status)),
  earlier: () => only()?.status === "queued", later: () => only()?.status === "queued",
  relink: () => only() && only().status !== "done" && only().kind !== "torrent", unshare: () => chosen().some((d) => d.sharing), zip: () => /\.zip$/i.test(only()?.filename || only()?.url.split("?")[0] || ""),
};

async function act(what) {
  let ids = [...picked];
  if (what === "start") ids = chosen().filter((d) => !active(d) && d.status !== "done").map((d) => d.id);
  if (what === "enqueue") ids = chosen().filter((d) => ["paused", "error"].includes(d.status)).map((d) => d.id);
  try { await call("Act", what, ids); } catch (e) { message(why(e)); }
  refresh();
}
const toggle = () => act(chosen().some(active) ? "pause" : "start");
const activate = () => (only()?.status === "done" ? act("open") : only() && toggle());

function rowMenu() {
  return [
    ["Open file", () => act("open"), can.open()], ["Open folder", () => act("folder"), can.folder()], null,
    ["Start", () => act("start"), can.start()], ["Pause", () => act("pause"), can.pause()], ["Start over", () => act("restart"), can.restart()], null,
    ["Put in queue", () => act("enqueue"), can.enqueue()], ["Move earlier in queue", () => act("earlier"), can.earlier()],
    ["Move later in queue", () => act("later"), can.later()], null,
    ["Refresh link…", relinkDialog, can.relink()], ["Stop sharing", () => act("unshare"), can.unshare()], ["Copy link", () => call("Copy", chosen().map((d) => d.url).join("\n"))],
    ["Look inside archive…", zipDialog, can.zip()], null, ["Remove…", removeDialog, can.remove()],
  ];
}

// The menu closes itself. A popover="auto" takes letting go of the right button for a click outside, and closes at once.
let menuFrom = null;
function closeMenu() {
  const menu = $("menu");
  if (!menu.matches(":popover-open")) return;
  const inside = menu.contains(document.activeElement);
  menu.hidePopover();
  if (inside) menuFrom?.focus();
}
addEventListener("pointerdown", (e) => { if (!$("menu").contains(e.target)) closeMenu(); }, true);
addEventListener("resize", closeMenu);
addEventListener("blur", closeMenu);

function openMenu(items, x, y) {
  const menu = $("menu");
  closeMenu();
  menuFrom = document.activeElement;
  menu.replaceChildren(...items.map((it) => it ? h("button", { role: "menuitem", disabled: it[2] === false, onclick: () => { closeMenu(); it[1](); } }, it[0]) : h("hr")));
  menu.showPopover();
  menu.style.left = `${Math.min(x, innerWidth - menu.offsetWidth - 8)}px`;
  menu.style.top = `${Math.max(8, Math.min(y, innerHeight - menu.offsetHeight - 8))}px`;
  menu.querySelector("button:enabled")?.focus();
}
$("menu").onkeydown = (e) => {
  if (e.key === "Escape" || e.key === "Tab") { e.preventDefault(); return closeMenu(); }
  if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
  e.preventDefault();
  const all = [...$("menu").querySelectorAll("button:enabled")];
  all.at((all.indexOf(document.activeElement) + (e.key === "ArrowDown" ? 1 : -1)) % all.length).focus();
};

$("new").onclick = () => {
  const r = $("new").getBoundingClientRect();
  openMenu([["Single link…", () => addDialog({})], ["Many links…", () => batchDialog([])], ["Video from a page…", () => mediaDialog({})], ["Whole playlist…", () => playlistDialog({})], ["Torrent…", () => torrentDialog({})],
    ["Files from a site…", grabDialog], null, ["Export links…", () => call("Export", [...picked]).catch((e) => message(why(e)))],
    ["Clear finished from list", () => call("ClearFinished").then(refresh)], ["Quit", () => call("Quit")]], r.left, r.bottom + 4);
};
$("paste").onkeydown = (e) => {
  if (e.key !== "Enter" || !$("paste").value.trim()) return;
  openLink({ url: $("paste").value.trim() });
  $("paste").value = "";
};

const tools = {};
for (const [key, name, label, run] of [["start", "start", "Start", () => act("start")], ["pause", "pause", "Pause", () => act("pause")],
  ["remove", "remove", "Remove", () => removeDialog()], ["limit", "gauge", "Limit speed", toggleLimit], ["queues", "clock", "Queues", () => queueDialog()],
  ["settings", "gear", "Settings", () => settingsDialog()]]) {
  tools[key] = h("button", { className: "quiet", title: label, "aria-label": label, onclick: run }, icon(name), key === "settings" ? null : h("span", { className: "t" }, label));
  $("tools").append(tools[key]);
}

async function toggleLimit() {
  if (!state.settings.limit) return settingsDialog("Connection");
  await call("SetLimitOn", !state.settings.limitOn);
  refresh();
}

addEventListener("keydown", (e) => {
  if (document.querySelector("dialog[open]") || $("menu").matches(":popover-open")) return;
  const typing = e.target.matches?.("input, textarea, select");
  if (e.key === "Delete" && !typing && picked.size) removeDialog();
  if (!(e.ctrlKey || e.metaKey)) return;
  const run = { n: () => addDialog({}), b: () => batchDialog([]), m: () => mediaDialog({}), p: () => playlistDialog({}), g: grabDialog, t: () => queueDialog(), ",": () => settingsDialog(), f: () => $("search").focus(), q: () => call("Quit") }[e.key];
  if (run) { e.preventDefault(); run(); }
});
addEventListener("contextmenu", (e) => { if (!e.target.matches("input, textarea")) e.preventDefault(); });
addEventListener("dragover", (e) => e.preventDefault());
addEventListener("drop", async (e) => {
  e.preventDefault();
  const file = [...e.dataTransfer.files].find((f) => /\.torrent$/i.test(f.name));
  if (file) return openTorrentFile(file);
  const links = await call("FindLinks", e.dataTransfer.getData("text/uri-list") || e.dataTransfer.getData("text/plain"));
  if (links.length) offer(links);
});
const offer = (links, extra = {}) => (links.length === 1 ? openLink({ ...extra, url: links[0] }) : batchDialog(links, extra));
// Video sites get the dialog that lets you choose a quality; everything else is a file.
async function openLink(p) {
  const kind = await call("MediaKind", p.url).catch(() => "");
  if (kind === "torrent") torrentDialog(p);
  else if (kind === "playlist") playlistDialog(p);
  else if (kind || p.page) mediaDialog(p);
  else addDialog(p);
}

// --- sidebar, details, footer -------------------------------------------------------------------
let sideKey = "";
function renderSide() {
  const groups = [
    ["Downloads", [["status:all", "All", "down"], ["status:open", "In progress", "start"], ["status:done", "Finished", "check"], ["status:error", "Failed", "alert"]]],
    ["Categories", [...state.settings.categories.map((c) => c.name), "Other"].map((n) => [`category:${n}`, n, n])],
    ["Queues", state.queues.map((q) => [`queue:${q.name}`, q.name, q.scheduled ? "clock" : "lines"])],
  ];
  if (!groups.some(([, items]) => items.some(([k]) => k === view))) view = "status:all";
  const key = JSON.stringify(groups);
  if (key !== sideKey) {
    sideKey = key;
    $("side").replaceChildren(...groups.flatMap(([title, items]) => [h("h2", {}, title), ...items.map(([k, label, ic]) => {
      const b = h("button", { onclick: () => { view = k; render(); } }, icon(ic), h("span", {}, label), h("span", { className: "n" }));
      b.dataset.v = k;
      return b;
    })]));
  }
  for (const b of $("side").querySelectorAll("button")) {
    b.setAttribute("aria-current", b.dataset.v === view);
    text(b.lastChild, String(state.rows.filter((d) => matches(d, b.dataset.v)).length || ""));
  }
}

const detail = { el: $("detail"), id: null };
function renderDetail() {
  const d = only();
  detail.el.hidden = !d;
  if (!d) { detail.id = null; return; }
  if (detail.id !== d.id) {
    detail.id = d.id;
    const fact = (k) => [h("dt", {}, k), (detail[k] = h("dd"))];
    const limit = h("input", { type: "number", min: 0, step: 100, value: d.limit ? d.limit / 1000 : "", placeholder: "No limit", id: "own-limit",
      onchange: () => call("SetLimit", d.id, Math.max(0, Number(limit.value) || 0) * 1000) });
    detail.limit = h("div", { className: "line" }, h("label", { className: "muted", htmlFor: "own-limit" }, "Speed limit"), limit, h("span", { className: "muted" }, "KB/s"));
    detail.el.replaceChildren(detail.name = h("h2"), detail.state = h("p"), detail.lanes = h("canvas", { id: "lanes" }), detail.graph = h("canvas", { id: "graph" }),
      h("dl", {}, ...["From", "Saved to", "Resume", "Time", "Queue", ...(d.kind === "torrent" ? ["Sent to others"] : [])].flatMap(fact)), detail.limit);
  }
  text(detail.name, d.filename || d.url);
  text(detail.state, describe(d));
  detail.state.className = d.status === "error" ? "bad" : "muted";
  detail.lanes.hidden = d.status === "done" || d.total <= 0;
  if (!detail.lanes.hidden) drawLanes(detail.lanes, d);
  const speeds = history.get(d.id) ?? [];
  detail.graph.hidden = speeds.length < 2;
  if (speeds.length > 1) drawGraph(detail.graph, speeds);
  text(detail.From, d.kind === "torrent" ? "Torrent" : new URL(d.url).hostname);
  detail.From.title = d.url;
  text(detail["Saved to"], d.path || d.folder || "Chosen when it starts");
  text(detail.Resume, d.kind !== "file" || d.resumable ? "Yes" : d.probed ? "No, starts over" : "Not known yet");
  text(detail.Time, span(d.elapsed) + (d.status === "done" && d.elapsed > 1 ? `, ${size(d.received / d.elapsed)}/s on average` : ""));
  text(detail.Queue, d.queue);
  if (d.kind === "torrent") text(detail["Sent to others"], size(d.uploaded));
  detail.limit.hidden = d.status === "done";
}

function render() {
  if (!state) return;
  renderSide();
  renderList();
  renderDetail();
  for (const k of ["start", "pause", "remove"]) tools[k].disabled = !can[k]();
  tools.limit.setAttribute("aria-pressed", state.settings.limitOn);
  const live = state.rows.filter(active), speed = live.reduce((n, d) => n + d.speed, 0);
  text($("foot"), (live.length ? `${live.length} active · ${size(speed)}/s` : "Idle") + (state.settings.limitOn ? ` · limited to ${size(state.settings.limit)}/s` : ""));
  $("problem").hidden = !state.problem;
  text($("problem"), state.problem);
  const q = view.startsWith("queue:") && state.queues.find((x) => `queue:${x.name}` === view);
  $("run").hidden = !q;
  if (q) { text($("run"), q.running ? "Stop queue" : "Start queue"); $("run").onclick = () => call("RunQueue", q.name, !q.running).then(refresh); }
}
$("search").oninput = $("sort").onchange = render;

const dark = matchMedia("(prefers-color-scheme: dark)");
function applyTheme() {
  const t = state?.settings.theme ?? "system";
  document.documentElement.dataset.theme = t === "system" ? (dark.matches ? "dark" : "light") : t;
}
dark.onchange = applyTheme;
applyTheme();

async function refresh() {
  try {
    state = await call("State");
  } catch (e) {
    text($("foot"), `Lost contact with the app: ${why(e)}`);
    return;
  }
  for (const d of state.rows) {
    if (!active(d)) continue;
    const s = history.get(d.id) ?? [];
    s.push(d.speed);
    history.set(d.id, s.slice(-120));
  }
  applyTheme();
  render();
  waiting.push(...state.requests);
  nextRequest();
}

// Requests from the browser open one dialog at a time.
const waiting = [];
let opening = false;
async function nextRequest() {
  if (!waiting.length || opening || document.querySelector("dialog[open]")) return;
  opening = true;
  try { await answer(waiting.shift()); } finally { opening = false; }
}
async function answer({ action, payload: p }) {
  const extra = { referer: p.referer, cookies: p.cookies, agent: p.user_agent, filename: p.filename };
  if (action === "add") addDialog({ ...extra, url: p.url });
  else if (action === "batch") await offer(p.urls, extra);
  else if (action === "media") await (p.playlist ? playlistDialog({ ...extra, url: p.url }) : openLink({ ...extra, url: p.url, streams: p.streams ?? [], page: true }));
  else countdown(action);
}

// --- dialogs ------------------------------------------------------------------------------------
function dialog(title, width, ...body) {
  const id = `t${Math.random().toString(36).slice(2)}`;
  const el = h("dialog", { "aria-labelledby": id, style: `--w:${width}px` }, h("h1", { id }, title), ...body);
  el.onclose = () => { el.gone = true; el.after?.(); el.remove(); nextRequest(); };
  document.body.append(el);
  closeMenu();
  el.showModal();
  return el;
}
const btn = (label, onclick, className = "") => h("button", { type: "button", className, onclick }, label);
const input = (value = "", props = {}) => h("input", { type: "text", value: value ?? "", spellcheck: false, autocomplete: "off", ...props });
const number = (value, min, max, props = {}) => h("input", { type: "number", value, min, max, className: "short", ...props });
const choice = (options, value) => {
  const s = h("select", {}, options.map((o) => (Array.isArray(o) ? h("option", { value: o[0] }, o[1]) : h("option", { value: o }, o))));
  s.value = value;
  return s;
};
const tick = (label, checked = false) => {
  const box = h("input", { type: "checkbox", checked });
  const el = h("label", { className: "tick" }, box, label);
  el.box = box;
  return el;
};
let fieldId = 0;
function fields(...pairs) {
  return h("div", { className: "fields" }, pairs.flatMap(([label, el]) => {
    const target = el.matches("input, select, textarea") ? el : el.querySelector("input, select");
    if (label && target) target.id ||= `f${++fieldId}`;
    return [h("label", { htmlFor: target?.id ?? "" }, label), el];
  }));
}
const queueChoice = () => choice(state.queues.map((q) => q.name), view.startsWith("queue:") ? view.slice(6) : state.queues[0].name);
function folderLine(edit) {
  return h("div", { className: "line" }, edit, btn("Browse…", async () => {
    const p = await call("PickFolder", edit.value).catch(() => "");
    if (p) { edit.value = p; edit.dispatchEvent(new Event("input")); }
  }));
}
function message(textValue) {
  const el = dialog("Downloop", 420, h("p", {}, textValue), h("div", { className: "end" }, btn("OK", () => el.close(), "primary")));
}

function addDialog({ url = "", filename = "", referer = "", cookies = "", agent = "" }) {
  let named = !!filename, placed = false, turn = 0, timer;
  const link = input(url, { placeholder: "https://" }), name = input(filename, { placeholder: "Taken from the server" });
  const cat = choice([...state.settings.categories.map((c) => c.name), "Other"], "Other"), folder = input("", { placeholder: "Chosen by category" });
  const queue = queueChoice(), info = h("p", { className: "muted", role: "status" });
  const conns = number(state.settings.connections, 1, 32), limit = number("", 0, 10000000, { placeholder: "No limit" });
  const user = input(), pass = input("", { type: "password" }), ref = input(referer), checksum = input("", { placeholder: "MD5, SHA-1, SHA-256 or SHA-512" });
  const options = () => ({ url: link.value, filename: name.value.trim(), folder: folder.value.trim(), category: name.value ? cat.value : "", queue: queue.value,
    connections: Number(conns.value), limit: (Number(limit.value) || 0) * 1000, user: user.value, password: pass.value, referer: ref.value, checksum: checksum.value, cookies, agent });
  const place = async () => {
    const p = await call("Place", name.value);
    cat.value = p.category;
    if (!placed) folder.value = p.folder;
  };
  const probe = async () => {
    const mine = ++turn;
    if (!link.value.trim()) return void (info.textContent = "");
    if (await call("MediaKind", link.value).catch(() => "")) {
      if (mine === turn && !el.gone) { el.close(); openLink({ url: link.value, referer: ref.value }); }
      return;
    }
    info.textContent = "Checking the link…";
    let note;
    try {
      const p = await call("Probe", options());
      if (mine !== turn || el.gone) return;
      if (!named) { name.value = p.name; cat.value = p.category; if (!placed) folder.value = p.folder; }
      note = [size(p.size), p.resumable ? "can be paused and resumed" : "cannot be resumed: this server only sends whole files"];
      if (p.page) note.push("this link is a web page; for a video on it use New, Video from a page");
      if (p.known) note.push("already in your list");
      note = note.join(" · ");
    } catch (e) { note = why(e); }
    if (mine === turn) info.textContent = note;
  };
  const add = async (start) => {
    try {
      const id = await call("Add", options(), start);
      picked.clear(); picked.add(id); cursor = id;
      if (!matches({ status: "active", queue: queue.value, category: cat.value }, view)) view = "status:all";
      el.close();
      refresh();
    } catch (e) { info.textContent = why(e); }
  };
  link.oninput = () => { clearTimeout(timer); timer = setTimeout(probe, 500); };
  user.onchange = pass.onchange = ref.onchange = probe;
  name.oninput = () => { named = true; place(); };
  folder.oninput = () => { placed = true; };
  cat.onchange = async () => { folder.value = await call("FolderFor", cat.value); };
  const el = dialog("Add download", 580,
    fields(["Link", link], ["Name", name], ["Category", cat], ["Save in", folderLine(folder)], ["Queue", queue]), info,
    h("details", {}, h("summary", {}, "More options"), fields(["Connections", conns], ["Speed limit, KB/s", limit], ["User name", user], ["Password", pass], ["Referring page", ref], ["Checksum", checksum])),
    h("div", { className: "end" }, btn("Cancel", () => el.close()), btn("Add to queue", () => add(false)), btn("Download now", () => add(true), "primary")));
  link.onkeydown = (e) => { if (e.key === "Enter") add(true); };
  if (named) place();
  if (url) probe();
}

function picker() {
  const filter = input("", { placeholder: "Show only links containing…", "aria-label": "Filter links" }), list = h("ul", { className: "pick" });
  const mark = (on) => list.querySelectorAll("li:not([hidden]) input").forEach((b) => { b.checked = on; });
  filter.oninput = () => { for (const li of list.children) li.hidden = !li.dataset.u.toLowerCase().includes(filter.value.toLowerCase()); };
  const el = h("div", {}, h("div", { className: "line" }, filter, btn("Select shown", () => mark(true)), btn("Clear", () => mark(false))), list);
  el.add = (urls) => {
    list.append(...urls.map((u) => { const li = h("li", {}, h("label", { title: u }, h("input", { type: "checkbox", checked: true }), h("span", {}, u))); li.dataset.u = u; return li; }));
    filter.oninput();
  };
  el.set = (urls) => { list.replaceChildren(); el.add(urls); };
  el.count = () => list.children.length;
  el.chosen = () => [...list.querySelectorAll("li:not([hidden])")].filter((li) => li.querySelector("input").checked).map((li) => li.dataset.u);
  return el;
}

function manyFooter(pick, status, extra, ...left) {
  const queue = queueChoice(), start = tick("Start the queue now", true);
  queue.style.width = "150px";
  queue.setAttribute("aria-label", "Queue");
  return h("div", { className: "end" }, queue, start, h("span", { className: "push" }), ...left, btn("Cancel", (e) => e.target.closest("dialog").close()),
    btn("Add downloads", async (e) => {
      const urls = pick.chosen();
      if (!urls.length) return void (status.textContent = "Select at least one link.");
      const go = e.target;
      go.disabled = true;
      status.textContent = "Adding…";
      try {
        const { problem } = await call("AddMany", urls, { ...extra(), queue: queue.value }, start.box.checked);
        go.closest("dialog")?.close();
        if (problem) message(`Some links could not be added.\n${problem}`);
      } catch (e) { status.textContent = why(e); go.disabled = false; }
      refresh();
    }, "primary"));
}

function batchDialog(links, extra = {}) {
  const box = h("textarea", { rows: 5, spellcheck: false, value: links.join("\n"), "aria-label": "Links" }), pick = picker(), status = h("p", { className: "muted", role: "status" });
  let timer;
  const expand = async () => {
    try {
      const urls = await call("Expand", box.value);
      pick.set(urls);
      status.textContent = urls.length ? `${urls.length} links` : "";
    } catch (e) { status.textContent = why(e); }
  };
  box.oninput = () => { clearTimeout(timer); timer = setTimeout(expand, 250); };
  dialog("Add many links", 700, h("p", { className: "muted" }, "One link per line, or a pattern: photo[001-120].jpg makes 120 links and disc[a-d].iso makes four."),
    box, pick, status, manyFooter(pick, status, () => ({ referer: extra.referer, cookies: extra.cookies, agent: extra.agent }),
      btn("Open a list…", async () => { const found = await call("OpenList").catch(() => []); if (found.length) { box.value = found.join("\n"); expand(); } })));
  expand();
}

function grabDialog() {
  const link = input("", { placeholder: "https://" }), types = input("pdf zip jpg png mp3 mp4", { placeholder: "Empty = every file" });
  const depth = number(1, 0, 5), same = tick("Stay on this site", true), pick = picker();
  const status = h("p", { className: "muted", role: "status" }, "Reads up to 200 pages and respects the site's robots.txt.");
  let timer;
  const poll = async () => {
    const g = await call("Grab");
    if (el.gone) return;
    pick.add(g.files.slice(pick.count()));
    status.textContent = g.status;
    scan.textContent = g.running ? "Stop" : "Look for files";
    if (g.running) timer = setTimeout(poll, 300);
  };
  const scan = btn("Look for files", async () => {
    if (scan.textContent === "Stop") return void call("StopGrab");
    pick.set([]);
    try {
      await call("StartGrab", { start: link.value, depth: Number(depth.value), sameHost: same.box.checked, exts: types.value.split(/[\s,]+/).filter(Boolean) });
      clearTimeout(timer);
      poll();
    } catch (e) { status.textContent = why(e); }
  });
  const el = dialog("Files from a site", 700, fields(["Start page", link], ["File types", types], ["Levels to follow", depth], ["", same]),
    h("div", { className: "line" }, scan), status, pick, manyFooter(pick, status, () => ({ referer: link.value })));
  el.after = () => call("StopGrab");
  status.style.marginTop = "10px";
}

function mediaDialog({ url = "", referer = "", filename = "", streams = [] }) {
  const link = input(url, { placeholder: "Page or stream link" }), status = h("p", { className: "muted", role: "status" }), list = h("ul", { className: "pick" });
  const subs = subtitleFields();
  const queue = queueChoice(), more = h("p", { hidden: true }, "This video is part of a playlist. ", btn("Get the whole playlist…", () => { el.close(); playlistDialog({ url: link.value, referer }); }));
  const played = h("select", { "aria-label": "Played on the page", hidden: true }, streams.map((s, i) => h("option", { value: s }, `${i + 1}. ${new URL(s).pathname.split("/").pop() || s}`)));
  let title = "", turn = 0, source = "";
  // What the page played, for sites that yt-dlp does not know. Tries the next one until one can be read.
  const fallback = async (mine, reason) => {
    for (const s of streams.slice(0, 5)) {
      status.textContent = "This page cannot be read. Trying what it played…";
      const m = await call("Formats", s, referer).catch(() => null);
      if (mine !== turn || el.gone) return;
      if (!m) continue;
      played.value = s;
      played.hidden = streams.length < 2;
      return offer(m, s, filename || m.title);
    }
    status.textContent = why(reason);
  };
  const offer = (m, from, name) => {
    source = from;
    status.textContent = title = name;
    subs.offer(m.subtitles);
    list.replaceChildren(...m.formats.map((f, i) => h("li", {}, h("label", {}, h("input", { type: "radio", name: "format", value: f.id, checked: !i }), h("span", {}, f.label),
      h("span", { className: "n" }, f.size ? `about ${size(f.size)}` : "")))));
    go.disabled = later.disabled = false;
  };
  played.onchange = async () => {
    const mine = ++turn;
    list.replaceChildren();
    go.disabled = later.disabled = true;
    status.textContent = "Reading the stream…";
    try {
      const m = await call("Formats", played.value, referer);
      if (mine === turn) offer(m, played.value, filename || m.title);
    } catch (e) { if (mine === turn) status.textContent = why(e); }
  };
  const look = async () => {
    const mine = ++turn, kind = await call("MediaKind", link.value).catch(() => "");
    if (mine !== turn || el.gone) return;
    if (kind === "playlist" || kind === "torrent") { el.close(); return openLink({ url: link.value, referer }); }
    more.hidden = kind !== "both";
    played.hidden = true;
    status.textContent = "Reading the page…";
    list.replaceChildren();
    go.disabled = later.disabled = true;
    try {
      const m = await call("Formats", link.value, referer);
      if (mine === turn) offer(m, link.value, m.title);
    } catch (e) {
      if (mine !== turn) return;
      if (link.value === url && streams.length) await fallback(mine, e);
      else status.textContent = why(e);
    }
  };
  const add = async (start) => {
    try {
      await call("Add", { url: source, kind: "media", filename: `${title}.mp4`, mediaFormat: list.querySelector("input:checked").value, referer, queue: queue.value, ...subs.read() }, start);
      el.close();
      refresh();
    } catch (e) { status.textContent = why(e); }
  };
  const go = btn("Download", () => add(true), "primary"), later = btn("Add to queue", () => add(false));
  go.disabled = later.disabled = true;
  queue.style.width = "150px";
  queue.setAttribute("aria-label", "Queue");
  link.setAttribute("aria-label", "Page or stream link");
  link.onkeydown = (e) => { if (e.key === "Enter") look(); };
  const el = dialog("Video from a page", 580, h("div", { className: "line" }, link, btn("Find video", look)), h("div", { style: "height:10px" }), status, more, played, list, fields(...subs.rows),
    h("p", { className: "muted" }, "Only download video you have the right to keep. Copy-protected (DRM) streams do not work."),
    h("div", { className: "end" }, queue, h("span", { className: "push" }), btn("Cancel", () => el.close()), later, go));
  if (url) look();
  else call("Pairing").then((p) => { if (!p.ytDlp) status.textContent = "This needs the yt-dlp program, which is not installed."; });
}

const QUALITY = [["q:best", "Best available"], ["q:2160", "Up to 2160p (4K)"], ["q:1440", "Up to 1440p"], ["q:1080", "Up to 1080p"], ["q:720", "Up to 720p"], ["q:480", "Up to 480p"], ["q:sound", "Sound only"]];
const clock = (s) => (s >= 3600 ? [s / 3600, (s % 3600) / 60, s % 60] : [s / 60, s % 60]).map((n, i) => String(Math.floor(n)).padStart(i ? 2 : 1, "0")).join(":");

function playlistDialog({ url = "", referer = "" }) {
  const link = input(url, { placeholder: "Playlist or channel link", "aria-label": "Playlist or channel link" }), status = h("p", { className: "muted", role: "status" });
  const filter = input("", { placeholder: "Show only titles containing…", "aria-label": "Filter videos" }), list = h("ul", { className: "pick" });
  const quality = choice(QUALITY, "q:1080"), folder = input("", { placeholder: "Named after the playlist" }), queue = queueChoice();
  const subs = subtitleFields(true);
  const numbers = tick("Number the files in playlist order", true), start = tick("Start the queue now", true);
  let all = [], title = "", placed = false, turn = 0;
  const boxes = () => [...list.querySelectorAll("li:not([hidden]) input")];
  const chosen = () => all.filter((_, i) => { const li = list.children[i]; return !li.hidden && li.querySelector("input").checked; });
  const count = () => {
    const some = chosen(), seconds = some.reduce((n, v) => n + v.duration, 0);
    go.disabled = !some.length;
    go.textContent = `Download ${some.length} video${some.length === 1 ? "" : "s"}`;
    if (all.length) status.textContent = `${title} · ${some.length} of ${all.length} selected${seconds ? ` · ${clock(seconds)}` : ""}${missing ? ` · ${missing} private or deleted` : ""}`;
  };
  let missing = 0;
  const place = async () => {
    if (title && !placed) folder.value = await call("PlaylistFolder", title, quality.value);
  };
  const look = async () => {
    const mine = ++turn;
    all = [];
    list.replaceChildren();
    count();
    status.textContent = "Reading the playlist. A long one can take a minute…";
    try {
      const p = await call("Playlist", link.value, referer);
      if (mine !== turn || el.gone) return;
      ({ title, missing } = p);
      all = p.items;
      list.append(...all.map((v) => h("li", {}, h("label", { title: v.url }, h("input", { type: "checkbox", checked: !v.known, onchange: count }), h("span", {}, `${v.number}. ${v.title}`),
        h("span", { className: "n" }, v.known ? "already in your list" : v.duration ? clock(v.duration) : "")))));
      filter.oninput();
      place();
    } catch (e) { if (mine === turn) status.textContent = why(e); }
  };
  const mark = (on) => { boxes().forEach((b) => { b.checked = on; }); count(); };
  const go = btn("Download", async () => {
    go.disabled = true;
    try {
      await call("AddPlaylist", chosen(), { mediaFormat: quality.value, folder: folder.value.trim(), referer, queue: queue.value, ...subs.read() }, numbers.box.checked ? String(all.length).length : 0, start.box.checked);
      el.close();
    } catch (e) { status.textContent = why(e); go.disabled = false; }
    refresh();
  }, "primary");
  filter.oninput = () => { [...list.children].forEach((li, i) => { li.hidden = !all[i].title.toLowerCase().includes(filter.value.toLowerCase()); }); count(); };
  folder.oninput = () => { placed = true; };
  quality.onchange = place;
  link.onkeydown = (e) => { if (e.key === "Enter") look(); };
  queue.style.width = "150px";
  queue.setAttribute("aria-label", "Queue");
  const el = dialog("Whole playlist", 700, h("div", { className: "line" }, link, btn("Read playlist", look)), h("div", { style: "height:10px" }), status,
    h("div", { className: "line" }, filter, btn("Select shown", () => mark(true)), btn("Clear", () => mark(false))), list,
    fields(["Quality", quality], ...subs.rows, ["Save in", folderLine(folder)], ["", numbers]),
    h("p", { className: "muted" }, "Only download video you have the right to keep."),
    h("div", { className: "end" }, queue, start, h("span", { className: "push" }), btn("Cancel", () => el.close()), go));
  count();
  if (url) look();
}

// The subtitle controls of both video dialogs. A playlist asks for languages, since each video offers others.
function subtitleFields(many = false) {
  const lang = many ? input("", { placeholder: "None. For example: en, hi, fr" }) : choice([["", "None"]], "");
  const auto = tick("Automatic captions will do when there is nothing better", true), where = choice([["", "In a separate file (SRT)"], ["in", "Inside the video (MKV)"]], "");
  const line = h("div", { className: "line" }, lang, where);
  where.setAttribute("aria-label", "Where to put subtitles");
  const show = () => { where.disabled = auto.box.disabled = !lang.value.trim(); };
  lang.oninput = lang.onchange = show;
  show();
  return {
    rows: many ? [["Subtitles", line], ["", auto]] : [["Subtitles", line]],
    offer: (tracks) => {
      lang.replaceChildren(...[["", tracks.length ? "None" : "None offered"], ...tracks.map((t) => [t.code, t.name + (t.auto ? " (automatic)" : "")])].map(([v, l]) => h("option", { value: v }, l)));
      show();
    },
    read: () => ({ subtitles: lang.value.trim(), autoSubs: many ? auto.box.checked : true, embedSubs: where.value === "in" }),
  };
}

async function openTorrentFile(file) {
  const bytes = new Uint8Array(await file.arrayBuffer());
  let raw = "";
  for (let i = 0; i < bytes.length; i += 8192) raw += String.fromCharCode(...bytes.subarray(i, i + 8192));
  try { torrentDialog({ url: await call("TorrentData", btoa(raw)) }); } catch (e) { message(why(e)); }
}

function torrentDialog({ url = "", referer = "", cookies = "", agent = "" }) {
  const link = input(url, { placeholder: "magnet:?… or a link to a .torrent file", "aria-label": "Magnet or torrent link" }), status = h("p", { className: "muted", role: "status" });
  const filter = input("", { placeholder: "Show only files containing…", "aria-label": "Filter files" }), list = h("ul", { className: "pick" });
  const folder = input("", { placeholder: "Chosen by category" }), queue = queueChoice();
  let info = null, turn = 0;
  const chosen = () => info.files.filter((_, i) => list.children[i].querySelector("input").checked);
  const count = () => {
    const some = info ? chosen() : [];
    go.disabled = later.disabled = info ? !some.length || info.known : !/^magnet:/i.test(link.value.trim());
    if (info) status.textContent = `${info.name} · ${some.length} of ${info.files.length} files · ${size(some.reduce((n, f) => n + f.size, 0))}${info.known ? " · already in your list" : ""}`;
  };
  const look = async () => {
    const mine = ++turn;
    info = null;
    list.replaceChildren();
    if (!link.value.trim()) return count();
    count();
    status.textContent = /^magnet:/i.test(link.value.trim()) ? "Asking others for the list of files. This can take a minute…" : "Reading the torrent…";
    try {
      const t = await call("Torrent", { url: link.value.trim(), referer, cookies, agent });
      if (mine !== turn || el.gone) return;
      list.append(...t.files.map((f) => h("li", {}, h("label", { title: f.path }, h("input", { type: "checkbox", checked: true, onchange: count }), h("span", {}, f.path), h("span", { className: "n" }, size(f.size))))));
      info = t;
      filter.oninput();
    } catch (e) { if (mine === turn) { status.textContent = why(e); } }
    if (mine === turn) count();
  };
  const mark = (on) => { list.querySelectorAll("li:not([hidden]) input").forEach((b) => { b.checked = on; }); count(); };
  const add = async (start) => {
    const some = info ? chosen() : [], all = !info || some.length === info.files.length;
    try {
      const id = await call("Add", { url: info?.url ?? link.value.trim(), kind: "torrent", filename: info?.name ?? "", files: all ? [] : some.map((f) => f.index), total: some.reduce((n, f) => n + f.size, 0),
        folder: folder.value.trim(), queue: queue.value }, start);
      picked.clear(); picked.add(id); cursor = id;
      el.close();
      refresh();
    } catch (e) { status.textContent = why(e); }
  };
  const go = btn("Download", () => add(true), "primary"), later = btn("Add to queue", () => add(false));
  filter.oninput = () => { [...list.children].forEach((li, i) => { li.hidden = !info.files[i].path.toLowerCase().includes(filter.value.toLowerCase()); }); };
  link.onkeydown = (e) => { if (e.key === "Enter") look(); };
  link.oninput = () => { turn++; info = null; list.replaceChildren(); count(); };
  queue.style.width = "150px";
  queue.setAttribute("aria-label", "Queue");
  const el = dialog("Torrent", 700, h("div", { className: "line" }, link, btn("Show files", look),
    btn("Open a file…", async () => { try { const m = await call("PickTorrent"); if (m) { link.value = m; look(); } } catch (e) { status.textContent = why(e); } })), h("div", { style: "height:10px" }), status,
    h("div", { className: "line" }, filter, btn("Select shown", () => mark(true)), btn("Clear", () => mark(false))), list, fields(["Save in", folderLine(folder)]),
    h("p", { className: "muted" }, "Only download what you have the right to. Others with this torrent can see your internet address, and get parts from you while you download."),
    h("div", { className: "end" }, queue, h("span", { className: "push" }), btn("Cancel", () => el.close()), later, go));
  el.after = () => call("StopTorrent");
  count();
  if (url) look();
}

function zipDialog() {
  const d = only(), status = h("p", { className: "muted", role: "status" }, "Reading the archive's index…"), list = h("ul", { className: "pick" });
  const el = dialog(`Look inside ${d.filename || "archive"}`, 580, status, list, h("div", { className: "end" }, btn("Close", () => el.close(), "primary")));
  call("Zip", d.id).then((all) => {
    status.textContent = `${all.length} files, ${size(all.reduce((n, f) => n + f.size, 0))} unpacked`;
    list.append(...all.map((f) => h("li", {}, h("label", {}, h("span", {}, f.name), h("span", { className: "n" }, size(f.size))))));
  }, (e) => { status.textContent = `Could not read it: ${why(e)}`; });
}

function relinkDialog() {
  const d = only(), link = input(d.url, { "aria-label": "New link" }), status = h("p", { className: "bad", role: "alert" });
  const el = dialog("Refresh link", 580, h("p", {}, "When a link expires, copy a new one for the same file from the site and paste it here. What you already have is kept."), link, status,
    h("div", { className: "end" }, btn("Cancel", () => el.close()), btn("Use link and resume", () => call("Refresh", d.id, link.value).then(() => { el.close(); refresh(); }, (e) => { status.textContent = why(e); }), "primary")));
  link.select();
}

function removeDialog() {
  const all = chosen();
  if (!all.length) return;
  const files = tick("Also delete the finished files");
  const el = dialog("Remove downloads", 460, h("p", {}, all.length > 1 ? `Remove ${all.length} downloads from the list?` : `Remove “${all[0].filename || all[0].url}” from the list?`),
    h("p", { className: "muted" }, "Unfinished data is deleted. Finished files stay on your disk."), all.some((d) => d.status === "done") ? files : null,
    h("div", { className: "end" }, btn("Cancel", () => el.close()), btn("Remove", async () => {
      el.close();
      await call("Remove", all.map((d) => d.id), files.box.checked).catch((e) => message(why(e)));
      refresh();
    }, "danger")));
}

const FINISH = [["none", "Do nothing"], ["quit", "Close Downloop"], ["suspend", "Suspend the computer"], ["shutdown", "Turn off the computer"], ["command", "Run a command"]];
function queueDialog() {
  const all = structuredClone(state.queues).map((q) => ({ ...q, was: q.name }));
  let at = Math.max(0, all.findIndex((q) => `queue:${q.name}` === view));
  const names = h("nav"), form = h("div"), status = h("p", { className: "muted", role: "status" }, "Schedules run while Downloop is open, including in the tray.");
  const draw = () => {
    const q = all[at];
    names.replaceChildren(...all.map((x, i) => { const b = btn(x.name || "Unnamed", () => { at = i; draw(); }); b.setAttribute("aria-current", i === at); return b; }),
      h("div", { className: "line", style: "margin-top:10px" }, btn("New", () => {
        let n = 1;
        while (all.some((x) => x.name === `Queue ${n}`)) n++;
        all.push({ name: `Queue ${n}`, concurrent: 3, start: "01:00", stop: "", days: [0, 1, 2, 3, 4, 5, 6], onFinish: "none", command: "" });
        at = all.length - 1;
        draw();
      }), h("button", { type: "button", disabled: all.length < 2, onclick: () => { all.splice(at, 1); at = Math.max(0, at - 1); draw(); } }, "Delete")));
    const name = input(q.name, { oninput: () => { q.name = name.value; names.children[at].textContent = name.value || "Unnamed"; } });
    const many = number(q.concurrent, 1, 20, { onchange: () => { q.concurrent = Number(many.value); } });
    const auto = tick("Start by itself", q.scheduled);
    const start = h("input", { type: "time", className: "short", value: q.start, onchange: () => { q.start = start.value; } });
    const stop = h("input", { type: "time", className: "short", value: q.stop, onchange: () => { q.stop = stop.value; } });
    const days = h("div", { className: "days" }, [1, 2, 3, 4, 5, 6, 0].map((n) => {
      const t = tick(["Su", "Mo", "Tu", "We", "Th", "Fr", "Sa"][n], q.days.includes(n));
      t.box.onchange = () => { q.days = t.box.checked ? [...q.days, n] : q.days.filter((x) => x !== n); };
      return t;
    }));
    const finish = choice(FINISH, q.onFinish), command = input(q.command, { placeholder: "Command to run", "aria-label": "Command to run", oninput: () => { q.command = command.value; } });
    const enable = () => { for (const x of [start, stop, ...days.querySelectorAll("input")]) x.disabled = !auto.box.checked; command.hidden = finish.value !== "command"; };
    auto.box.onchange = () => { q.scheduled = auto.box.checked; enable(); };
    finish.onchange = () => { q.onFinish = finish.value; enable(); };
    form.replaceChildren(fields(["Name", name], ["Downloads at once", many], ["Schedule", auto], ["Start at", start], ["Stop at (optional)", stop], ["On days", days], ["When finished", finish], ["", command]));
    enable();
  };
  draw();
  const el = dialog("Queues and schedule", 720, h("div", { className: "split" }, names, form), status,
    h("div", { className: "end" }, btn("Cancel", () => el.close()), btn("Save", () => call("SaveQueues", all).then(() => { el.close(); refresh(); }, (e) => { status.textContent = why(e); status.className = "bad"; }), "primary")));
}

function table(heads, keys, rows) {
  const body = h("tbody");
  const add = (r = {}) => body.append(h("tr", {}, keys.map((k, i) => h("td", {}, input(r[k], { "aria-label": heads[i], type: k === "password" ? "password" : "text" }))),
    h("td", {}, h("button", { type: "button", className: "quiet", "aria-label": "Remove row", title: "Remove", onclick: (e) => e.target.closest("tr").remove() }, icon("remove")))));
  rows.forEach(add);
  const el = h("div", { className: "wide" }, h("table", {}, h("thead", {}, h("tr", {}, heads.map((t) => h("th", {}, t)), h("th"))), body), btn("Add row", () => { add(); body.lastChild.querySelector("input").focus(); }));
  el.read = () => [...body.children].map((tr) => Object.fromEntries([...tr.querySelectorAll("input")].map((x, i) => [keys[i], x.value.trim()]))).filter((r) => r[keys[0]]);
  return el;
}

async function settingsDialog(open = "General") {
  const [s, pair] = await Promise.all([call("Settings"), call("Pairing")]);
  const ticks = {}, box = (key, label) => ["", (ticks[key] = tick(label, s[key]))];
  const wide = (t) => h("p", { className: "muted wide" }, t);
  const theme = choice([["system", "Follow the system"], ["light", "Light"], ["dark", "Dark"]], s.theme), scan = input(s.scanCommand, { placeholder: "for example: clamscan --no-summary {file}" });
  const conns = number(s.connections, 1, 32), tries = number(s.maxRetries, 0, 100), wait = number(s.timeout, 5, 300), limit = number(s.limit ? s.limit / 1000 : "", 0, 10000000, { placeholder: "No limit" });
  const proxy = choice([["system", "Use the system's proxy"], ["none", "No proxy"], ["manual", "This proxy:"]], s.proxyMode), proxyUrl = input(s.proxyUrl, { placeholder: "http://user:pass@host:8080 or socks5://host:1080", "aria-label": "Proxy address" });
  const agent = input(s.userAgent), folder = input(s.folder), port = number(s.port, 1024, 65535), min = number(s.captureMinKb, 0, 1000000);
  const ratio = number(s.shareRatio, 0.1, 1000, { step: 0.1 }), upload = number(s.uploadLimit ? s.uploadLimit / 1000 : "", 0, 10000000, { placeholder: "No limit" });
  const cats = table(["Category", "Folder", "File types"], ["name", "folder", "exts"], s.categories), logins = table(["Site", "User name", "Password"], ["host", "user", "password"], s.logins);
  const code = input(pair.token, { readOnly: true }), where = input(pair.folder, { readOnly: true });
  const section = (...kids) => { const f = fields(...kids.filter(Array.isArray)); f.prepend(...kids.filter((k) => !Array.isArray(k))); return f; };
  const pages = {
    General: section(["Appearance", theme], box("clipboard", "Offer files and videos when I copy their link"), box("notify", "Show a message when a download ends"), box("closeToTray", "Keep running in the tray when I close the window"),
      box("resumeOnStart", "Continue unfinished downloads at start"), box("autostart", "Start with the computer, in the tray"), ["Virus scan command", scan]),
    Connection: section(["Connections per download", conns], ["Tries after an error", tries], ["Time out after, seconds", wait], ["Speed limit when on, KB/s", limit], ["Proxy", proxy], ["", proxyUrl], ["Identify as", agent]),
    Folders: h("div", {}, section(["Main folder", folderLine(folder)], box("categoryFolders", "Sort files into category folders")), cats),
    Torrents: section(wide("Torrents are new in Downloop. Others who download the same torrent can see your internet address, and get parts from you while you download."),
      box("share", "Keep sharing after a download has finished"), ["Stop sharing at ratio", ratio], ["Upload limit, KB/s", upload]),
    "Site logins": h("div", {}, wide("Used automatically for the site and its subdomains. Stored unencrypted in a file only your account can read."), logins),
    Browser: section(wide("Load the extension folder in your browser, then paste the pairing code in the page that opens. The README has the steps for each browser."),
      ["Pairing code", h("div", { className: "line" }, code, btn("Copy", () => call("Copy", pair.token)))], ["Extension folder", h("div", { className: "line" }, where, btn("Copy", () => call("Copy", pair.folder)))],
      box("askBrowser", "Ask before starting a download from the browser"), ["Leave files smaller than, KB", min], ["Port (after restart)", port]),
  };
  const bar = h("div", { className: "tabs", role: "tablist" }), status = h("p", { className: "bad", role: "alert" });
  const show = (name) => { for (const b of bar.children) b.setAttribute("aria-selected", b.textContent === name); for (const [k, p] of Object.entries(pages)) p.parentNode.hidden = k !== name; };
  bar.append(...Object.keys(pages).map((k) => h("button", { type: "button", role: "tab", onclick: () => show(k) }, k)));
  bar.onkeydown = (e) => { const to = { ArrowRight: "nextSibling", ArrowLeft: "previousSibling" }[e.key]; if (to) { e.target[to]?.focus(); e.target[to]?.click(); } };
  const el = dialog("Settings", 680, bar, ...Object.entries(pages).map(([k, p]) => h("div", { role: "tabpanel", "aria-label": k }, p)), status,
    h("div", { className: "end" }, h("span", { className: "muted push" }, `Downloop ${state.version}`), btn("Cancel", () => el.close()), btn("Save", async () => {
      const kb = (Number(limit.value) || 0) * 1000;
      const next = { ...s, theme: theme.value, scanCommand: scan.value.trim(), connections: Number(conns.value), maxRetries: Number(tries.value), timeout: Number(wait.value), limit: kb, limitOn: s.limitOn && kb > 0,
        proxyMode: proxy.value, proxyUrl: proxyUrl.value.trim(), userAgent: agent.value.trim(), folder: folder.value.trim(), categories: cats.read(), logins: logins.read(), port: Number(port.value), captureMinKb: Number(min.value), shareRatio: Number(ratio.value) || 1, uploadLimit: (Number(upload.value) || 0) * 1000,
        ...Object.fromEntries(Object.entries(ticks).map(([k, t]) => [k, t.box.checked])) };
      try { await call("SaveSettings", next); el.close(); refresh(); } catch (e) { status.textContent = why(e); }
    }, "primary")));
  show(open);
}

function countdown(what) {
  let left = 60;
  const line = h("p", { role: "status" }), says = { quit: "Downloop will close", suspend: "The computer will be suspended", shutdown: "The computer will turn off" }[what];
  const go = () => { el.close(); call("Finish", what).catch((e) => message(why(e))); };
  const step = () => { line.textContent = `${says} in ${left} seconds.`; if (left-- <= 0) go(); };
  const el = dialog("Queue finished", 400, line, h("div", { className: "end" }, btn("Do it now", go), btn("Cancel", () => el.close(), "primary")));
  const timer = setInterval(step, 1000);
  el.after = () => clearInterval(timer);
  step();
}

(async function loop() {
  await refresh();
  setTimeout(loop, 500);
})();

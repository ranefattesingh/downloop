const api = globalThis.browser ?? chrome;
const $ = (id) => document.getElementById(id);

api.storage.local.get({ token: "", port: 47615, skipSites: [] }).then((c) => {
  $("token").value = c.token;
  $("port").value = c.port;
  $("skip").value = c.skipSites.join("\n");
});

$("form").addEventListener("submit", async (e) => {
  e.preventDefault();
  await api.storage.local.set({
    token: $("token").value.trim(),
    port: Number($("port").value),
    skipSites: $("skip").value.split(/\s+/).filter(Boolean),
  });
  const { value, error } = await api.runtime.sendMessage({ do: "ping" });
  $("state").textContent = value ? `Connected to Lanehaul ${value.version}` : error;
  $("state").className = value ? "" : "bad";
});

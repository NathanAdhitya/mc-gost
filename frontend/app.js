import { Service } from "./bindings/mc-gost/internal/ui/index.js";

const $ = (id) => document.getElementById(id);
const statePill = $("state");
const logEl = $("log");
let lastLogID = 0;
let rendered = new Map();
let settings = null;

function text(node, value) {
  node.textContent = value === undefined || value === null || value === "" ? "—" : String(value);
}

function showError(prefix, err) {
  const msg = err && err.message ? err.message : String(err);
  $("settings-msg").textContent = `${prefix}: ${msg}`;
  console.error(err);
}

async function refreshStatus() {
  try {
    const st = await Service.GetStatus();
    statePill.textContent = st.state;
    statePill.className = "pill" + (st.state === "Connected" ? " connected" : st.state === "Error" ? " error" : "");
    text($("listening"), st.listening);
    text($("last-host"), st.lastHost);
    text($("tunnel"), st.tunnel);
    text($("active"), st.active);
    text($("crypt"), st.crypt);
    text($("mode"), st.mode);
    text($("mtu"), st.mtu || "");
    text($("key"), st.key);
    text($("last-error"), st.lastError);
    text($("version"), st.version);
    const notice = $("notice");
    if (st.notice) {
      $("notice-text").textContent = st.notice;
      notice.classList.remove("hidden");
    } else {
      notice.classList.add("hidden");
    }
    const warning = $("dns-warning");
    if (st.dnsWarning && !st.dnsWarningDismissed) {
      $("dns-warning-text").textContent = st.dnsWarning;
      warning.classList.remove("hidden");
    } else {
      warning.classList.add("hidden");
    }
  } catch (err) {
    console.error("status", err);
  }
}

async function refreshLogs(reset = false) {
  try {
    if (reset) {
      lastLogID = 0;
      rendered = new Map();
      logEl.replaceChildren();
    }
    const entries = await Service.GetLogs(lastLogID);
    const filter = $("level-filter").value;
    const textFilter = $("log-text").value.trim().toLowerCase();
    for (const e of entries) {
      lastLogID = Math.max(lastLogID, e.id);
      if (!passesFilter(e.level, filter)) continue;
      if (textFilter && !String(e.message).toLowerCase().includes(textFilter)) continue;
      if (rendered.has(e.id)) continue;
      const line = document.createElement("div");
      line.className = e.level;
      const ts = new Date(e.time).toLocaleTimeString();
      line.textContent = `${ts} ${String(e.level).toUpperCase().padEnd(5)} ${e.message}`;
      logEl.appendChild(line);
      rendered.set(e.id, true);
    }
    if ($("autoscroll").checked) logEl.scrollTop = logEl.scrollHeight;
    while (logEl.childElementCount > 2000) logEl.firstElementChild.remove();
    if (rendered.size > 4000) rendered.clear();
  } catch (err) {
    console.error("logs", err);
  }
}

function passesFilter(level, filter) {
  if (filter === "all") return true;
  if (filter === "info") return level !== "debug";
  if (filter === "warn") return level === "warn" || level === "error";
  if (filter === "error") return level === "error";
  return true;
}

function num(id) {
  const raw = $(id).value.trim();
  if (raw === "") return null;
  const n = Number(raw);
  return Number.isFinite(n) ? Math.trunc(n) : null;
}

function collectOverrides() {
  const ack = $("acknodelay").value;
  return {
    mtu: num("mtu"),
    sndwnd: num("sndwnd"),
    rcvwnd: num("rcvwnd"),
    nodelay: num("nodelay"),
    interval: num("interval"),
    resend: num("resend"),
    nc: num("nc"),
    dscp: num("dscp"),
    acknodelay: ack === "" ? null : ack === "true",
  };
}

function setField(id, value) {
  $(id).value = value === null || value === undefined ? "" : String(value);
}

function fillSettings(s) {
  settings = s;
  $("port").value = s.listenPort;
  $("start-minimized").checked = !!s.startMinimized;
  const o = s.overrides || {};
  setField("mtu", o.mtu);
  setField("sndwnd", o.sndwnd);
  setField("rcvwnd", o.rcvwnd);
  setField("nodelay", o.nodelay);
  setField("interval", o.interval);
  setField("resend", o.resend);
  setField("nc", o.nc);
  setField("dscp", o.dscp);
  $("acknodelay").value = o.acknodelay === null || o.acknodelay === undefined ? "" : String(o.acknodelay);
}

async function loadSettings() {
  try {
    fillSettings(await Service.GetSettings());
  } catch (err) {
    showError("load settings", err);
  }
}

function applyPreset(name) {
  const presets = {
    default: { mtu: null, sndwnd: null, rcvwnd: null, nodelay: null, interval: null, resend: null, nc: null, dscp: null, acknodelay: null },
    lossy: { mtu: 1200, sndwnd: 1024, rcvwnd: 1024, nodelay: 0, interval: 40, resend: 2, nc: 1, dscp: 0, acknodelay: false },
    lowlatency: { mtu: 1400, sndwnd: 1024, rcvwnd: 1024, nodelay: 1, interval: 10, resend: 2, nc: 1, dscp: 0, acknodelay: true },
  };
  const p = presets[name];
  for (const [k, v] of Object.entries(p)) {
    if (k === "acknodelay") $("acknodelay").value = v === null ? "" : String(v);
    else setField(k, v);
  }
}

async function saveSettings() {
  try {
    const current = await Service.GetSettings();
    const next = {
      ...current,
      listenPort: Number($("port").value),
      startMinimized: $("start-minimized").checked,
      overrides: collectOverrides(),
    };
    await Service.SaveSettings(next);
    $("settings-msg").textContent = "Saved.";
    await loadSettings();
    await refreshStatus();
  } catch (err) {
    showError("save", err);
  }
}

$("pause").onclick = () => Service.Pause();
$("resume").onclick = () => Service.Resume().catch((e) => showError("resume", e));
$("retry").onclick = () => Service.Retry().then(refreshStatus).catch((e) => showError("retry", e));
$("dns-dismiss").onclick = () => Service.DismissDNSWarning().then(refreshStatus).catch((e) => showError("dismiss", e));
$("clear-log").onclick = () => Service.ClearLogs().then(() => refreshLogs(true));
$("copy-log").onclick = async () => {
  try {
    await navigator.clipboard.writeText(logEl.innerText);
    $("settings-msg").textContent = "Log copied.";
  } catch (err) {
    showError("copy log", err);
  }
};
$("level-filter").onchange = () => refreshLogs(true);
$("log-text").oninput = () => refreshLogs(true);
$("save-settings").onclick = saveSettings;
$("preset-default").onclick = () => applyPreset("default");
$("preset-lossy").onclick = () => applyPreset("lossy");
$("preset-lowlatency").onclick = () => applyPreset("lowlatency");

$("open-log").onclick = () => Service.OpenLogFolder().catch((e) => showError("open log folder", e));

$("doctor-run").onclick = async () => {  const domain = $("doctor-domain").value.trim();
  if (!domain) return;
  $("doctor-out").textContent = "Running checks…";
  try {
    const res = await Service.RunDoctor(domain);
    $("doctor-out").textContent = formatDoctor(res);
  } catch (err) {
    $("doctor-out").textContent = err && err.message ? err.message : String(err);
  }
};

function formatDoctor(res) {
  const lines = [];
  for (const c of res.checks || []) {
    lines.push(`[${c.ok ? "ok" : c.warning ? "warn" : "FAIL"}] ${c.name}: ${c.detail}`);
  }
  if (res.tunnel) lines.push(`tunnel: ${res.tunnel} crypt=${res.crypt} mode=${res.mode} mtu=${res.mtu}`);
  lines.push(res.summary);
  return lines.join("\n");
}

await loadSettings();
await refreshStatus();
await refreshLogs(true);
setInterval(refreshStatus, 1000);
setInterval(() => refreshLogs(false), 1000);
setInterval(async () => {
  try { $("log-dir").textContent = "Logs: " + (await Service.LogDir()); } catch (_) {}
}, 5000);

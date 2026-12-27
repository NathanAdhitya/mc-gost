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
    const devActive = !!st.developerMode;
    $("dev-warning").classList.toggle("hidden", !devActive);
    $("dev-enable-panel").classList.toggle("hidden", devActive);
    $("dev-active-panel").classList.toggle("hidden", !devActive);
  } catch (err) {
    console.error("status", err);
  }
}

const SVG_NS = "http://www.w3.org/2000/svg";
const HISTORY_MS = 60000;
const HISTORY_MAX = 240;

let statsPrev = null;
let statsPrevAt = 0;
let statsHistory = [];

function fmtBytes(n) {
  const v = Math.max(0, Number(n) || 0);
  if (v < 1024) return `${Math.round(v)} B`;
  const units = ["KiB", "MiB", "GiB", "TiB"];
  let x = v / 1024;
  let i = 0;
  while (x >= 1024 && i < units.length - 1) {
    x /= 1024;
    i++;
  }
  const digits = x >= 100 ? 0 : x >= 10 ? 1 : 2;
  return `${x.toFixed(digits)} ${units[i]}`;
}

function fmtRate(n) { return `${fmtBytes(n)}/s`; }

function fmtRateNumber(n) {
  const v = Number(n) || 0;
  if (v <= 0) return "0";
  if (v < 10) return v.toFixed(1);
  if (v < 1000) return String(Math.round(v));
  return Math.round(v).toLocaleString("en-US");
}

function fmtCount(n) {
  const v = Math.max(0, Math.round(Number(n) || 0));
  return v.toLocaleString("en-US");
}

function fmtMs(ms) {
  const v = Number(ms) || 0;
  if (v <= 0) return "0 ms";
  if (v < 10) return `${v.toFixed(1)} ms`;
  return `${Math.round(v)} ms`;
}

function fmtAge(seconds) {
  let s = Math.max(0, Math.floor(Number(seconds) || 0));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${String(s % 60).padStart(2, "0")}s`;
  const h = Math.floor(m / 60);
  return `${h}h ${String(m % 60).padStart(2, "0")}m`;
}

function counterRate(cur, prev, dtMs) {
  if (prev === undefined || prev === null || dtMs <= 0) return 0;
  const delta = Number(cur) - Number(prev);
  if (!Number.isFinite(delta) || delta < 0) return 0;
  return delta / (dtMs / 1000);
}

function updateStats(st, rates) {
  const p = st.proxy || {};
  const t = st.tunnel || {};
  const k = t.kcp || {};

  $("stat-active").textContent = fmtCount(p.active);
  $("stat-active-sub").textContent = `${fmtCount(p.connected)} tunneled`;
  $("stat-total").textContent = fmtCount(p.total);
  $("stat-total-sub").textContent = `${fmtCount(p.status)} status · ${fmtCount(p.login)} login`;

  $("stat-up").textContent = fmtRate(rates.up);
  $("stat-up-sub").textContent = `${fmtBytes(t.upBytes)} total`;
  $("stat-down").textContent = fmtRate(rates.down);
  $("stat-down-sub").textContent = `${fmtBytes(t.downBytes)} total`;
  $("stat-wire-out").textContent = fmtRate(rates.wireOut);
  $("stat-wire-out-sub").textContent = `${fmtBytes(k.outBytes)} total`;
  $("stat-wire-in").textContent = fmtRate(rates.wireIn);
  $("stat-wire-in-sub").textContent = `${fmtBytes(k.inBytes)} total`;

  const ratio = k.outSegs > 0 ? (k.retransSegs / k.outSegs) * 100 : 0;
  $("stat-retrans").textContent = `${fmtRateNumber(rates.retrans)}/s`;
  $("stat-retrans-sub").textContent = `${fmtCount(k.retransSegs)} total · ${ratio.toFixed(2)}% of segments`;

  $("stat-sessions").textContent = `${fmtCount(t.healthy)} healthy`;
  let sessSub = `${fmtCount(t.generations)} cached · ${fmtCount(k.currEstab)} KCP estab · avg dial ${fmtMs(t.avgDialMs)}`;
  const extras = [];
  if (t.opening > 0) extras.push(`${fmtCount(t.opening)} opening`);
  if (t.tainted > 0) extras.push(`${fmtCount(t.tainted)} tainted`);
  if (extras.length) sessSub += ` · ${extras.join(" · ")}`;
  $("stat-sessions-sub").textContent = sessSub;

  const fails = Number(t.dialFailures) || 0;
  $("stat-errors").textContent = `${fmtCount(fails)} dial ${fails === 1 ? "fail" : "fails"}`;
  const inErrs = (Number(k.inErrs) || 0) + (Number(k.kcpInErrors) || 0) + (Number(k.inCsumErrors) || 0);
  $("stat-errors-sub").textContent = `${fmtCount(t.taints)} taints · ${fmtCount(inErrs)} KCP in errors`;
}

function renderSessions(sessions) {
  const body = $("sessions-body");
  body.replaceChildren();
  if (!sessions || sessions.length === 0) {
    const tr = document.createElement("tr");
    const td = document.createElement("td");
    td.colSpan = 7;
    td.className = "muted empty";
    td.textContent = "No tunnel sessions";
    tr.appendChild(td);
    body.appendChild(tr);
    return;
  }
  const knownStates = new Set(["healthy", "opening", "tainted", "unknown"]);
  for (const s of sessions) {
    const tr = document.createElement("tr");
    const state = knownStates.has(s.state) ? s.state : "unknown";
    const cells = [
      [fmtCount(s.generation), "num"],
      [s.endpoint || "—", "endpoint"],
      [s.state || "unknown", `state state-${state}`],
      [fmtCount(s.streams), "num"],
      [fmtBytes(s.upBytes), "num"],
      [fmtBytes(s.downBytes), "num"],
      [fmtAge(s.ageSeconds), "num"],
    ];
    for (const [value, cls] of cells) {
      const td = document.createElement("td");
      if (cls) td.className = cls;
      td.textContent = value;
      tr.appendChild(td);
    }
    body.appendChild(tr);
  }
}

function niceMax(v) {
  if (!Number.isFinite(v) || v <= 0) return 1;
  const exp = Math.floor(Math.log10(v));
  const base = Math.pow(10, exp);
  const frac = v / base;
  const nice = frac <= 1 ? 1 : frac <= 2 ? 2 : frac <= 5 ? 5 : 10;
  return nice * base;
}

function renderChart(svgId, samples, keys, classes, peakId, now, formatValue) {
  const svg = $(svgId);
  const W = 600;
  const H = 140;
  const PAD = 6;
  const t0 = now - HISTORY_MS;
  const visible = samples.filter((p) => p.t >= t0 && p.t <= now + 500);

  let peak = 0;
  for (const sample of visible) {
    for (const key of keys) {
      const v = Math.max(0, Number(sample[key]) || 0);
      if (v > peak) peak = v;
    }
  }
  const max = niceMax(peak);

  svg.replaceChildren();
  for (let i = 0; i <= 4; i++) {
    const y = PAD + ((H - 2 * PAD) * i) / 4;
    const line = document.createElementNS(SVG_NS, "line");
    line.setAttribute("x1", "0");
    line.setAttribute("x2", String(W));
    line.setAttribute("y1", y.toFixed(1));
    line.setAttribute("y2", y.toFixed(1));
    line.setAttribute("class", "grid");
    svg.appendChild(line);
  }

  for (const key of keys) {
    const pts = [];
    for (const sample of visible) {
      const v = Math.max(0, Number(sample[key]) || 0);
      const x = PAD + (W - 2 * PAD) * Math.min(1, Math.max(0, (sample.t - t0) / HISTORY_MS));
      const y = H - PAD - (H - 2 * PAD) * Math.min(1, v / max);
      pts.push([x, y]);
    }
    if (pts.length === 0) continue;
    let d = pts.map((pt, i) => `${i === 0 ? "M" : "L"}${pt[0].toFixed(2)} ${pt[1].toFixed(2)}`).join(" ");
    if (pts.length === 1) {
      d += ` L${(pts[0][0] + 0.05).toFixed(2)} ${pts[0][1].toFixed(2)}`;
    }
    const path = document.createElementNS(SVG_NS, "path");
    path.setAttribute("d", d);
    path.setAttribute("class", `series ${classes[key] || ""}`);
    svg.appendChild(path);
  }

  const peakEl = $(peakId);
  if (peakEl) peakEl.textContent = `peak ${formatValue(peak)}`;
}

async function refreshStats() {
  try {
    const st = await Service.GetStats();
    const now = performance.now();
    const dt = statsPrev ? now - statsPrevAt : 0;
    const prev = statsPrev;
    const prevT = prev ? prev.tunnel : null;
    const prevK = prevT ? prevT.kcp : null;
    const rates = {
      up: prevT ? counterRate(st.tunnel.upBytes, prevT.upBytes, dt) : 0,
      down: prevT ? counterRate(st.tunnel.downBytes, prevT.downBytes, dt) : 0,
      wireOut: prevK ? counterRate(st.tunnel.kcp.outBytes, prevK.outBytes, dt) : 0,
      wireIn: prevK ? counterRate(st.tunnel.kcp.inBytes, prevK.inBytes, dt) : 0,
      retrans: prevK ? counterRate(st.tunnel.kcp.retransSegs, prevK.retransSegs, dt) : 0,
    };
    if (prev && dt > 0) {
      statsHistory.push({ t: now, ...rates });
      const cutoff = now - HISTORY_MS;
      statsHistory = statsHistory.filter((p) => p.t >= cutoff);
      if (statsHistory.length > HISTORY_MAX) {
        statsHistory = statsHistory.slice(-HISTORY_MAX);
      }
    }
    statsPrev = st;
    statsPrevAt = now;
    updateStats(st, rates);
    renderSessions(st.tunnel.sessions || []);
    renderChart(
      "chart-throughput",
      statsHistory,
      ["up", "down", "wireOut", "wireIn"],
      { up: "line-up", down: "line-down", wireOut: "line-wire-out", wireIn: "line-wire-in" },
      "chart-throughput-peak",
      now,
      fmtRate,
    );
    renderChart(
      "chart-retrans",
      statsHistory,
      ["retrans"],
      { retrans: "line-retrans" },
      "chart-retrans-peak",
      now,
      (v) => `${fmtRateNumber(v)}/s`,
    );
  } catch (err) {
    console.error("stats", err);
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

$("dev-enable").onclick = async () => {
  const password = $("dev-password").value;
  const msg = $("dev-msg");
  if (!password) {
    msg.textContent = "Enter the developer password.";
    return;
  }
  try {
    await Service.EnableDeveloperMode(password);
    msg.textContent = "Developer mode enabled for this session.";
    await refreshStatus();
  } catch (err) {
    msg.textContent = err && err.message ? err.message : String(err);
  } finally {
    $("dev-password").value = "";
  }
};

$("dev-disable").onclick = async () => {
  const msg = $("dev-msg");
  try {
    await Service.DisableDeveloperMode();
    msg.textContent = "Developer mode disabled; normal protections restored.";
    await refreshStatus();
  } catch (err) {
    msg.textContent = err && err.message ? err.message : String(err);
  }
};

$("doctor-run").onclick = async () => {
  const domain = $("doctor-domain").value.trim();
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
  for (const c of (res && res.checks) || []) {
    lines.push(`[${c.ok ? "ok" : c.warning ? "warn" : "FAIL"}] ${c.name}: ${c.detail}`);
  }
  if (res && res.tunnel) lines.push(`tunnel: ${res.tunnel} crypt=${res.crypt} mode=${res.mode} mtu=${res.mtu}`);
  if (res && res.summary) lines.push(res.summary);
  return lines.join("\n");
}

await loadSettings();
await refreshStatus();
await refreshStats();
await refreshLogs(true);
setInterval(refreshStatus, 1000);
setInterval(refreshStats, 1000);
setInterval(() => refreshLogs(false), 1000);
setInterval(async () => {
  try { $("log-dir").textContent = "Logs: " + (await Service.LogDir()); } catch (_) {}
}, 5000);

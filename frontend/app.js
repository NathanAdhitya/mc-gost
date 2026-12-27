import { Service } from "./bindings/mc-gost/internal/ui/index.js";
import {
  OVERRIDE_FIELDS,
  PRESETS,
  collectOverrides as collectOverridesFromValues,
  formatOverrideValue,
  overrideControlId,
} from "./override-schema.js";
import {
  counterRate,
  errorMessage,
  fmtAge,
  fmtBytes,
  fmtCount,
  fmtMs,
  fmtRate,
  fmtRateNumber,
  formatDoctor,
  logEntryMatches,
  niceMax,
} from "./ui-utils.js";

const $ = (id) => document.getElementById(id);
const statePill = $("state");
const logEl = $("log");
const LOG_RESET_DEBOUNCE_MS = 200;

function text(node, value) {
  node.textContent = value === undefined || value === null || value === "" ? "—" : String(value);
}

// Poll/IPC errors stay visible until recovery, dismissal, or a bounded
// suppression window; action errors share the banner and auto-clear instead of
// being written into the save-settings message line.
const BANNER_SUPPRESS_MS = 30000;
const bannerErrors = new Map();
const bannerTimers = new Map();
const bannerSuppressTimers = new Map();
const loggedPollErrors = new Map();

function renderErrorBanner() {
  const banner = $("error-banner");
  if (bannerErrors.size === 0) {
    $("error-banner-text").textContent = "";
    banner.classList.add("hidden");
    return;
  }
  $("error-banner-text").textContent = Array.from(bannerErrors.values()).join(" · ");
  banner.classList.remove("hidden");
}

function suppressBannerSource(source) {
  const existing = bannerSuppressTimers.get(source);
  if (existing) clearTimeout(existing);
  const timer = setTimeout(() => {
    bannerSuppressTimers.delete(source);
  }, BANNER_SUPPRESS_MS);
  bannerSuppressTimers.set(source, timer);
}

function setBannerError(source, message, autoClearMs = 0) {
  if (bannerSuppressTimers.has(source)) return;
  const existingTimer = bannerTimers.get(source);
  if (existingTimer) {
    clearTimeout(existingTimer);
    bannerTimers.delete(source);
  }
  bannerErrors.set(source, message);
  renderErrorBanner();
  if (autoClearMs > 0) {
    const timer = setTimeout(() => {
      bannerTimers.delete(source);
      if (bannerErrors.get(source) === message) {
        bannerErrors.delete(source);
        renderErrorBanner();
      }
    }, autoClearMs);
    bannerTimers.set(source, timer);
  }
}

function clearBannerError(source) {
  const timer = bannerTimers.get(source);
  if (timer) {
    clearTimeout(timer);
    bannerTimers.delete(source);
  }
  loggedPollErrors.delete(source);
  if (bannerErrors.delete(source)) renderErrorBanner();
}

function reportPollError(source, err) {
  const message = `${source}: ${errorMessage(err)}`;
  if (loggedPollErrors.get(source) !== message) {
    console.error(source, err);
    loggedPollErrors.set(source, message);
  }
  setBannerError(source, message);
}

function showActionError(prefix, err) {
  console.error(prefix, err);
  setBannerError("action", `${prefix}: ${errorMessage(err)}`, 8000);
}

function clearActionError() {
  clearBannerError("action");
}

$("error-banner-dismiss").onclick = () => {
  for (const source of Array.from(bannerErrors.keys())) {
    clearBannerError(source);
    if (source !== "action") suppressBannerSource(source);
  }
  renderErrorBanner();
};

function renderOverrideFields() {
  const container = $("override-fields");
  container.replaceChildren();
  for (const field of OVERRIDE_FIELDS) {
    const controlId = overrideControlId(field);
    const cell = document.createElement("div");
    const label = document.createElement("label");
    label.htmlFor = controlId;
    label.textContent = field.label;
    if (field.hint) {
      const hint = document.createElement("span");
      hint.className = "hint";
      hint.textContent = ` ${field.hint}`;
      label.appendChild(hint);
    }

    let control;
    if (field.kind === "bool") {
      control = document.createElement("select");
      control.id = controlId;
      for (const [value, labelText] of [
        ["", field.blankLabel],
        ["true", "true"],
        ["false", "false"],
      ]) {
        const option = document.createElement("option");
        option.value = value;
        option.textContent = labelText;
        control.appendChild(option);
      }
    } else {
      control = document.createElement("input");
      control.id = controlId;
      control.type = "number";
      control.step = "1";
      if (field.min !== undefined && field.min !== null) {
        control.min = String(field.min);
      }
      if (field.max !== undefined && field.max !== null) {
        control.max = String(field.max);
      }
      if (field.blankLabel) control.placeholder = field.blankLabel;
    }

    cell.appendChild(label);
    cell.appendChild(control);
    container.appendChild(cell);
  }
}

function readOverrideInputs() {
  const values = {};
  for (const field of OVERRIDE_FIELDS) {
    const el = $(overrideControlId(field));
    if (el && field.kind === "int" && el.validity && el.validity.badInput) {
      // A number input with unparseable partial text reports value="" and
      // badInput=true; pass a sentinel so it is rejected instead of blank.
      values[field.key] = "invalid";
    } else {
      values[field.key] = el ? el.value : "";
    }
  }
  return values;
}

function collectOverrides() {
  return collectOverridesFromValues(readOverrideInputs());
}

function fillSettings(s) {
  $("port").value = s.listenPort;
  $("start-minimized").checked = !!s.startMinimized;
  $("dns-filter-check").checked = !!s.dnsFilterCheck;
  const o = s.overrides || {};
  for (const field of OVERRIDE_FIELDS) {
    const el = $(overrideControlId(field));
    if (el) el.value = formatOverrideValue(o[field.key]);
  }
}

async function loadSettings() {
  try {
    fillSettings(await Service.GetSettings());
    clearBannerError("settings");
  } catch (err) {
    console.error("load settings", err);
    setBannerError("settings", `load settings: ${errorMessage(err)}`);
  }
}

function clearSettingsMessage() {
  $("settings-msg").textContent = "";
}

function applyPreset(name) {
  const preset = PRESETS[name];
  if (!preset) return;
  for (const field of OVERRIDE_FIELDS) {
    const el = $(overrideControlId(field));
    if (el) el.value = formatOverrideValue(preset[field.key]);
  }
  clearSettingsMessage();
}

async function saveSettings() {
  const button = $("save-settings");
  if (button.disabled) return;
  button.disabled = true;
  clearActionError();
  clearSettingsMessage();
  try {
    const { overrides, errors } = collectOverrides();
    if (errors.length > 0) {
      $("settings-msg").textContent = `Invalid overrides: ${errors.join("; ")}`;
      return;
    }
    const portRaw = $("port").value.trim();
    if (!/^\d+$/.test(portRaw)) {
      $("settings-msg").textContent = "Listen port must be a whole number from 1 to 65535.";
      return;
    }
    const listenPort = Number(portRaw);
    if (!Number.isInteger(listenPort) || listenPort < 1 || listenPort > 65535) {
      $("settings-msg").textContent = "Listen port must be 1-65535.";
      return;
    }
    const current = await Service.GetSettings();
    const next = {
      ...current,
      listenPort,
      startMinimized: $("start-minimized").checked,
      dnsFilterCheck: $("dns-filter-check").checked,
      overrides,
    };
    await Service.SaveSettings(next);
    $("settings-msg").textContent = "Saved.";
    await loadSettings();
    await refreshStatus();
  } catch (err) {
    console.error("save", err);
    $("settings-msg").textContent = `Save failed: ${errorMessage(err)}`;
  } finally {
    button.disabled = false;
  }
}

let statusChain = Promise.resolve();

function refreshStatus() {
  const run = statusChain.then(doRefreshStatus, doRefreshStatus);
  statusChain = run.catch(() => {});
  return run;
}

async function doRefreshStatus() {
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
    clearBannerError("status");
  } catch (err) {
    reportPollError("status", err);
  }
}

const SVG_NS = "http://www.w3.org/2000/svg";
const HISTORY_MS = 60000;
const HISTORY_MAX = 240;

let statsPrev = null;
let statsPrevAt = 0;
let statsHistory = [];
let statsChain = Promise.resolve();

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

let lastSessionsSignature = null;

function renderSessions(sessions) {
  const body = $("sessions-body");
  const list = Array.isArray(sessions) ? sessions : [];
  const signature = JSON.stringify(
    list.map((s) => [s.generation, s.endpoint, s.state, s.streams, s.upBytes, s.downBytes, s.ageSeconds]),
  );
  if (signature === lastSessionsSignature) return;
  lastSessionsSignature = signature;

  body.replaceChildren();
  if (list.length === 0) {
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
  for (const s of list) {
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

function refreshStats() {
  const run = statsChain.then(doRefreshStats, doRefreshStats);
  statsChain = run.catch(() => {});
  return run;
}

async function doRefreshStats() {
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
    clearBannerError("stats");
  } catch (err) {
    reportPollError("stats", err);
  }
}

let logEpoch = 0;
let logLastID = 0;
let logRendered = new Set();
let logInFlight = false;
let logAgain = false;
let logResetTimer = 0;

function clearLogView() {
  logEpoch += 1;
  logLastID = 0;
  logRendered = new Set();
  logEl.replaceChildren();
}

function appendLogEntries(entries) {
  const filter = $("level-filter").value;
  const textFilter = $("log-text").value;
  let maxID = logLastID;
  for (const e of entries || []) {
    const id = Number(e.id);
    if (Number.isFinite(id) && id > maxID) maxID = id;
    if (!logEntryMatches(e, filter, textFilter)) continue;
    if (logRendered.has(e.id)) continue;
    logRendered.add(e.id);
    const line = document.createElement("div");
    line.className = e.level;
    const ts = new Date(e.time).toLocaleTimeString();
    line.textContent = `${ts} ${String(e.level).toUpperCase().padEnd(5)} ${e.message}`;
    logEl.appendChild(line);
  }
  if (maxID > logLastID) logLastID = maxID;
  if ($("autoscroll").checked) logEl.scrollTop = logEl.scrollHeight;
  while (logEl.childElementCount > 2000) logEl.firstElementChild.remove();
  if (logRendered.size > 4000) logRendered.clear();
}

async function startLogSync() {
  if (logInFlight) {
    logAgain = true;
    return;
  }
  logInFlight = true;
  logAgain = false;
  const epoch = logEpoch;
  const afterID = logLastID;
  try {
    const entries = await Service.GetLogs(afterID);
    if (epoch !== logEpoch) return;
    appendLogEntries(entries);
    clearBannerError("logs");
  } catch (err) {
    if (epoch === logEpoch) reportPollError("logs", err);
  } finally {
    logInFlight = false;
    if (logAgain && !logResetTimer) {
      logAgain = false;
      void startLogSync();
    }
  }
}

async function refreshLogs() {
  if (logResetTimer) return;
  if (logInFlight) return;
  await startLogSync();
}

let logMessageTimer = 0;

function setLogMessage(message) {
  if (logMessageTimer) {
    clearTimeout(logMessageTimer);
    logMessageTimer = 0;
  }
  $("log-msg").textContent = message;
  if (message) {
    logMessageTimer = setTimeout(() => {
      logMessageTimer = 0;
      $("log-msg").textContent = "";
    }, 5000);
  }
}

function requestLogReset(delayMs = 0) {
  if (logResetTimer) {
    clearTimeout(logResetTimer);
    logResetTimer = 0;
  }
  // Invalidate any in-flight response immediately, but keep the visible log
  // until the debounced reset actually runs so typing does not blank it.
  logEpoch += 1;
  logAgain = false;
  if (delayMs > 0) {
    logResetTimer = setTimeout(() => {
      logResetTimer = 0;
      clearLogView();
      if (logInFlight) {
        logAgain = true;
      } else {
        void startLogSync();
      }
    }, delayMs);
    return;
  }
  clearLogView();
  if (logInFlight) {
    logAgain = true;
  } else {
    void startLogSync();
  }
}

async function refreshLogDir() {
  try {
    $("log-dir").textContent = "Logs: " + (await Service.LogDir());
    clearBannerError("log dir");
  } catch (err) {
    reportPollError("log dir", err);
  }
}

function startPolling(task, intervalMs) {
  let stopped = false;
  let timer = 0;
  const tick = async () => {
    if (stopped) return;
    try {
      await task();
    } catch (err) {
      console.error("poll", err);
    } finally {
      if (!stopped) timer = setTimeout(tick, intervalMs);
    }
  };
  timer = setTimeout(tick, intervalMs);
  return () => {
    stopped = true;
    clearTimeout(timer);
  };
}

function runAction(button, prefix, action) {
  if (!button || button.disabled) return Promise.resolve();
  button.disabled = true;
  clearActionError();
  return Promise.resolve()
    .then(action)
    .catch((err) => showActionError(prefix, err))
    .finally(() => {
      button.disabled = false;
    });
}

$("pause").onclick = () =>
  runAction($("pause"), "pause", async () => {
    await Service.Pause();
    await refreshStatus();
  });
$("resume").onclick = () =>
  runAction($("resume"), "resume", async () => {
    await Service.Resume();
    await refreshStatus();
  });
$("retry").onclick = () =>
  runAction($("retry"), "retry", async () => {
    await Service.Retry();
    await refreshStatus();
  });
$("dns-dismiss").onclick = () =>
  runAction($("dns-dismiss"), "dismiss", async () => {
    await Service.DismissDNSWarning();
    await refreshStatus();
  });
$("clear-log").onclick = () =>
  runAction($("clear-log"), "clear log", async () => {
    setLogMessage("");
    await Service.ClearLogs();
    requestLogReset(0);
    setLogMessage("Log cleared.");
  });
$("copy-log").onclick = () =>
  runAction($("copy-log"), "copy log", async () => {
    setLogMessage("");
    await navigator.clipboard.writeText(logEl.innerText);
    setLogMessage("Log copied.");
  });
$("level-filter").onchange = () => {
  setLogMessage("");
  requestLogReset(0);
};
$("log-text").oninput = () => {
  setLogMessage("");
  requestLogReset(LOG_RESET_DEBOUNCE_MS);
};
$("save-settings").onclick = saveSettings;
$("preset-default").onclick = () => applyPreset("default");
$("preset-lossy").onclick = () => applyPreset("lossy");
$("preset-lowlatency").onclick = () => applyPreset("lowlatency");
$("override-fields").addEventListener("input", clearSettingsMessage);
$("override-fields").addEventListener("change", clearSettingsMessage);
$("port").addEventListener("input", clearSettingsMessage);
$("start-minimized").addEventListener("change", clearSettingsMessage);

$("open-log").onclick = () =>
  runAction($("open-log"), "open log folder", async () => {
    await Service.OpenLogFolder();
  });

$("dev-enable").onclick = async () => {
  const button = $("dev-enable");
  if (button.disabled) return;
  const password = $("dev-password").value;
  const msg = $("dev-msg");
  if (!password) {
    msg.textContent = "Enter the developer password.";
    return;
  }
  button.disabled = true;
  try {
    await Service.EnableDeveloperMode(password);
    msg.textContent = "Developer mode enabled for this session.";
    await refreshStatus();
  } catch (err) {
    msg.textContent = errorMessage(err);
  } finally {
    button.disabled = false;
    $("dev-password").value = "";
  }
};

$("dev-disable").onclick = async () => {
  const button = $("dev-disable");
  if (button.disabled) return;
  button.disabled = true;
  const msg = $("dev-msg");
  try {
    await Service.DisableDeveloperMode();
    msg.textContent = "Developer mode disabled; normal protections restored.";
    await refreshStatus();
  } catch (err) {
    msg.textContent = errorMessage(err);
  } finally {
    button.disabled = false;
  }
};

let doctorRunning = false;

$("doctor-run").onclick = async () => {
  if (doctorRunning) return;
  const domain = $("doctor-domain").value.trim();
  if (!domain) return;
  const button = $("doctor-run");
  doctorRunning = true;
  button.disabled = true;
  $("doctor-out").textContent = "Running checks…";
  try {
    const res = await Service.RunDoctor(domain);
    $("doctor-out").textContent = formatDoctor(res);
  } catch (err) {
    $("doctor-out").textContent = errorMessage(err);
  } finally {
    doctorRunning = false;
    button.disabled = false;
  }
};

renderOverrideFields();
await loadSettings();
await refreshStatus();
await refreshStats();
clearLogView();
await startLogSync();
startPolling(refreshStatus, 1000);
startPolling(refreshStats, 1000);
startPolling(refreshLogs, 1000);
startPolling(refreshLogDir, 5000);

// Pure formatting, filtering, and doctor-rendering helpers shared by the UI
// and node --test. No DOM dependencies.
export function errorMessage(err) {
  return err && err.message ? err.message : String(err);
}

export function fmtBytes(n) {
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

function trimFixed(value, digits) {
  const s = value.toFixed(digits);
  return s.includes(".") ? s.replace(/0+$/, "").replace(/\.$/, "") : s;
}

export function fmtRateNumber(n) {
  const v = Math.max(0, Number(n) || 0);
  if (v <= 0) return "0";
  if (v < 10) return trimFixed(v, 2);
  if (v < 1000) return String(Math.round(v));
  return Math.round(v).toLocaleString("en-US");
}

export function fmtRate(n) {
  const v = Math.max(0, Number(n) || 0);
  if (v > 0 && v < 1024) return `${fmtRateNumber(v)} B/s`;
  return `${fmtBytes(v)}/s`;
}

export function fmtCount(n) {
  const v = Math.max(0, Math.round(Number(n) || 0));
  return v.toLocaleString("en-US");
}

export function fmtMs(ms) {
  const v = Number(ms) || 0;
  if (v <= 0) return "0 ms";
  if (v < 10) return `${trimFixed(v, 1)} ms`;
  return `${Math.round(v)} ms`;
}

export function fmtAge(seconds) {
  const s = Math.max(0, Math.floor(Number(seconds) || 0));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${String(s % 60).padStart(2, "0")}s`;
  const h = Math.floor(m / 60);
  return `${h}h ${String(m % 60).padStart(2, "0")}m`;
}

export function counterRate(cur, prev, dtMs) {
  if (prev === undefined || prev === null || dtMs <= 0) return 0;
  const delta = Number(cur) - Number(prev);
  if (!Number.isFinite(delta) || delta < 0) return 0;
  return delta / (dtMs / 1000);
}

export function niceMax(v) {
  if (!Number.isFinite(v) || v <= 0) return 1;
  const exp = Math.floor(Math.log10(v));
  const base = Math.pow(10, exp);
  const frac = v / base;
  const nice = frac <= 1 ? 1 : frac <= 2 ? 2 : frac <= 5 ? 5 : 10;
  return nice * base;
}

export function passesFilter(level, filter) {
  if (filter === "all") return true;
  if (filter === "info") return level !== "debug";
  if (filter === "warn") return level === "warn" || level === "error";
  if (filter === "error") return level === "error";
  return true;
}

export function logEntryMatches(entry, levelFilter, textFilter) {
  if (!entry) return false;
  if (!passesFilter(entry.level, levelFilter)) return false;
  const needle = String(textFilter || "").trim().toLowerCase();
  if (!needle) return true;
  return String(entry.message ?? "").toLowerCase().includes(needle);
}

export function formatDoctor(res) {
  const lines = [];
  const checks = res && Array.isArray(res.checks) ? res.checks : [];
  for (const c of checks) {
    if (!c) continue;
    lines.push(`[${c.ok ? "ok" : c.warning ? "warn" : "FAIL"}] ${c.name}: ${c.detail}`);
  }
  if (res && res.tunnel) {
    lines.push(`tunnel: ${res.tunnel} crypt=${res.crypt} mode=${res.mode} mtu=${res.mtu}`);
  }
  if (res && res.summary) lines.push(res.summary);
  if (lines.length === 0) lines.push("No results returned.");
  return lines.join("\n");
}

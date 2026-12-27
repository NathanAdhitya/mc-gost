import test from "node:test";
import assert from "node:assert/strict";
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
  passesFilter,
} from "./ui-utils.js";

test("rate formatting keeps small nonzero rates visible", () => {
  assert.equal(fmtRate(0), "0 B/s");
  assert.equal(fmtRate(0.4), "0.4 B/s");
  assert.equal(fmtRate(0.04), "0.04 B/s");
  assert.equal(fmtRate(1.5), "1.5 B/s");
  assert.equal(fmtRate(1024), "1.00 KiB/s");
  assert.equal(fmtRateNumber(0), "0");
  assert.equal(fmtRateNumber(0.25), "0.25");
  assert.equal(fmtRateNumber(9.999), "10");
  assert.equal(fmtRateNumber(12.4), "12");
  assert.equal(fmtRateNumber(1500), "1,500");
});

test("byte, count, duration and age formatting stay bounded", () => {
  assert.equal(fmtBytes(0), "0 B");
  assert.equal(fmtBytes(1023), "1023 B");
  assert.equal(fmtBytes(1024), "1.00 KiB");
  assert.equal(fmtBytes(10 * 1024 * 1024), "10.0 MiB");
  assert.equal(fmtCount(12345), "12,345");
  assert.equal(fmtMs(0), "0 ms");
  assert.equal(fmtMs(5.5), "5.5 ms");
  assert.equal(fmtMs(1234), "1234 ms");
  assert.equal(fmtAge(59), "59s");
  assert.equal(fmtAge(61), "1m 01s");
  assert.equal(fmtAge(3660), "1h 01m");
});

test("counterRate handles missing, zero-delta and reset counters", () => {
  assert.equal(counterRate(100, null, 1000), 0);
  assert.equal(counterRate(100, 100, 0), 0);
  assert.equal(counterRate(100, 100, 1000), 0);
  assert.equal(counterRate(150, 100, 1000), 50);
  assert.equal(counterRate(50, 100, 1000), 0);
  assert.equal(counterRate(50, 100, 500), 0);
});

test("log filters match levels and case-insensitive text", () => {
  assert.equal(passesFilter("debug", "all"), true);
  assert.equal(passesFilter("debug", "info"), false);
  assert.equal(passesFilter("info", "info"), true);
  assert.equal(passesFilter("warn", "warn"), true);
  assert.equal(passesFilter("error", "warn"), true);
  assert.equal(passesFilter("info", "warn"), false);
  assert.equal(passesFilter("warn", "error"), false);

  const entry = { level: "info", message: "Connected to Example.COM" };
  assert.equal(logEntryMatches(entry, "all", ""), true);
  assert.equal(logEntryMatches(entry, "all", " example.com "), true);
  assert.equal(logEntryMatches(entry, "warn", "example"), false);
  assert.equal(logEntryMatches(entry, "all", "missing"), false);
  assert.equal(logEntryMatches(null, "all", ""), false);
});

test("formatDoctor renders partial results even when ok is false", () => {
  const res = {
    ok: false,
    summary: "one or more checks failed",
    tunnel: "tunnel.example.com:8443",
    crypt: "aes",
    mode: "fast",
    mtu: 1350,
    checks: [
      { name: "hostname", ok: true, warning: false, detail: "mc.example.com" },
      { name: "TXT + HTTPS config", ok: false, warning: false, detail: "timeout" },
      { name: "DNS filter", ok: false, warning: true, detail: "blocked" },
    ],
  };
  const output = formatDoctor(res);
  assert.match(output, /\[ok\] hostname: mc\.example\.com/);
  assert.match(output, /\[FAIL\] TXT \+ HTTPS config: timeout/);
  assert.match(output, /\[warn\] DNS filter: blocked/);
  assert.match(output, /tunnel: tunnel\.example\.com:8443 crypt=aes mode=fast mtu=1350/);
  assert.match(output, /one or more checks failed/);

  assert.equal(formatDoctor({ ok: false, summary: "bad domain", checks: [] }), "bad domain");
  assert.equal(formatDoctor(null), "No results returned.");
});

test("helpers handle edge values", () => {
  assert.equal(niceMax(0), 1);
  assert.equal(niceMax(-5), 1);
  assert.equal(niceMax(1), 1);
  assert.equal(niceMax(3), 5);
  assert.equal(niceMax(11), 20);
  assert.equal(errorMessage(new Error("boom")), "boom");
  assert.equal(errorMessage("boom"), "boom");
});

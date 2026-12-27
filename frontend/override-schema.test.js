import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  OVERRIDE_FIELDS,
  OVERRIDES_BY_KEY,
  PRESETS,
  collectOverrides,
  formatOverrideValue,
  overrideControlId,
  parseOverrideValue,
} from "./override-schema.js";

const EXPECTED_NUMERIC_RANGES = {
  mtu: [576, 1500],
  sndwnd: [64, 2048],
  rcvwnd: [64, 2048],
  nodelay: [0, 1],
  interval: [10, 100],
  resend: [0, 2],
  nc: [0, 1],
  dscp: [0, 63],
};

test("schema exposes the nine override fields with bounds and blank labels", () => {
  assert.equal(OVERRIDE_FIELDS.length, 9);
  const keys = OVERRIDE_FIELDS.map((field) => field.key).sort();
  assert.deepEqual(keys, [
    "acknodelay",
    "dscp",
    "interval",
    "mtu",
    "nc",
    "nodelay",
    "rcvwnd",
    "resend",
    "sndwnd",
  ]);
  for (const field of OVERRIDE_FIELDS) {
    assert.equal(OVERRIDES_BY_KEY[field.key], field);
    assert.ok(field.label);
    assert.ok(field.blankLabel);
    assert.ok(field.kind === "int" || field.kind === "bool");
    if (field.kind === "int") {
      assert.deepEqual([field.min, field.max], EXPECTED_NUMERIC_RANGES[field.key]);
      assert.ok(field.hint.includes(String(field.min)));
      assert.ok(field.hint.includes(String(field.max)));
    } else {
      assert.equal(field.key, "acknodelay");
    }
  }
});

test("presets cover every field and preserve explicit zero and false", () => {
  for (const name of ["default", "lossy", "lowlatency"]) {
    const preset = PRESETS[name];
    assert.ok(preset, `${name} preset exists`);
    assert.deepEqual(Object.keys(preset).sort(), OVERRIDE_FIELDS.map((f) => f.key).sort());
    for (const field of OVERRIDE_FIELDS) {
      const value = preset[field.key];
      if (name === "default") {
        assert.equal(value, null);
      } else if (field.kind === "bool") {
        assert.equal(typeof value, "boolean");
      } else {
        assert.equal(typeof value, "number");
        assert.ok(Number.isInteger(value));
        assert.ok(value >= field.min && value <= field.max);
      }
    }
  }
  assert.equal(PRESETS.lossy.nodelay, 0);
  assert.equal(PRESETS.lossy.dscp, 0);
  assert.equal(PRESETS.lossy.acknodelay, false);
  assert.equal(PRESETS.lowlatency.acknodelay, true);
});

test("generated override ids use the ov- namespace and never collide with static HTML ids", () => {
  const html = readFileSync(new URL("./index.html", import.meta.url), "utf8");
  const staticIds = new Set(Array.from(html.matchAll(/\bid="([^"]+)"/g), (match) => match[1]));
  const generated = new Set();
  for (const field of OVERRIDE_FIELDS) {
    const id = overrideControlId(field);
    assert.equal(id, `ov-${field.key}`);
    assert.equal(overrideControlId(field.key), id);
    assert.equal(staticIds.has(id), false, `${id} collides with static HTML`);
    assert.equal(generated.has(id), false, `duplicate override id ${id}`);
    generated.add(id);
  }
  assert.ok(staticIds.has("mtu"), "status MTU id is present so this guard covers the collision");

  const app = readFileSync(new URL("./app.js", import.meta.url), "utf8");
  assert.doesNotMatch(app, /\$\(field\.key\)/);
  assert.doesNotMatch(app, /label\.htmlFor\s*=\s*field\.key/);
  assert.doesNotMatch(app, /control\.id\s*=\s*field\.key/);
});

test("formatOverrideValue distinguishes blank from explicit zero and false", () => {
  assert.equal(formatOverrideValue(null), "");
  assert.equal(formatOverrideValue(undefined), "");
  assert.equal(formatOverrideValue(0), "0");
  assert.equal(formatOverrideValue(false), "false");
  assert.equal(formatOverrideValue(true), "true");
  assert.equal(formatOverrideValue(1200), "1200");
});

test("parseOverrideValue accepts blank, in-range values, and explicit zero/false", () => {
  const mtu = OVERRIDES_BY_KEY.mtu;
  const nodelay = OVERRIDES_BY_KEY.nodelay;
  const ack = OVERRIDES_BY_KEY.acknodelay;

  assert.deepEqual(parseOverrideValue(mtu, ""), { ok: true, value: null });
  assert.deepEqual(parseOverrideValue(mtu, "  "), { ok: true, value: null });
  assert.deepEqual(parseOverrideValue(mtu, "576"), { ok: true, value: 576 });
  assert.deepEqual(parseOverrideValue(mtu, "1500"), { ok: true, value: 1500 });
  assert.deepEqual(parseOverrideValue(mtu, "1200"), { ok: true, value: 1200 });
  assert.deepEqual(parseOverrideValue(mtu, 1300), { ok: true, value: 1300 });
  assert.deepEqual(parseOverrideValue(nodelay, "0"), { ok: true, value: 0 });
  assert.deepEqual(parseOverrideValue(nodelay, 0), { ok: true, value: 0 });

  assert.deepEqual(parseOverrideValue(ack, ""), { ok: true, value: null });
  assert.deepEqual(parseOverrideValue(ack, "true"), { ok: true, value: true });
  assert.deepEqual(parseOverrideValue(ack, "false"), { ok: true, value: false });
  assert.deepEqual(parseOverrideValue(ack, false), { ok: true, value: false });
  assert.equal(parseOverrideValue(ack, "yes").ok, false);
});

test("parseOverrideValue rejects non-numeric and out-of-range values with clear errors", () => {
  const mtu = OVERRIDES_BY_KEY.mtu;
  const interval = OVERRIDES_BY_KEY.interval;

  for (const bad of ["abc", "12.5", "1e3", "0x10", "--1"]) {
    const parsed = parseOverrideValue(mtu, bad);
    assert.equal(parsed.ok, false, `${bad} should be rejected`);
    assert.match(parsed.error, /MTU must be a whole number/);
  }
  assert.equal(parseOverrideValue(mtu, "999999999999999999999").ok, false);

  for (const bad of ["575", "0", "-1", "1501", 575, 1501]) {
    const parsed = parseOverrideValue(mtu, bad);
    assert.equal(parsed.ok, false, `${bad} should be rejected as out of range`);
    assert.match(parsed.error, /MTU must be between 576 and 1500/);
  }
  const intervalOut = parseOverrideValue(interval, "5");
  assert.equal(intervalOut.ok, false);
  assert.match(intervalOut.error, /Interval ms must be between 10 and 100/);
});

test("collectOverrides maps DOM strings and reports all invalid fields", () => {
  const good = collectOverrides({
    mtu: "1400",
    sndwnd: "",
    rcvwnd: "",
    nodelay: "0",
    interval: " 10 ",
    resend: "",
    nc: "",
    dscp: "",
    acknodelay: "false",
  });
  assert.deepEqual(good.errors, []);
  assert.deepEqual(good.overrides, {
    mtu: 1400,
    sndwnd: null,
    rcvwnd: null,
    nodelay: 0,
    interval: 10,
    resend: null,
    nc: null,
    dscp: null,
    acknodelay: false,
  });

  const bad = collectOverrides({ mtu: "big", interval: "5", acknodelay: "maybe" });
  assert.equal(bad.errors.length, 3);
  assert.ok(bad.errors.some((message) => /MTU must be a whole number/.test(message)));
  assert.ok(bad.errors.some((message) => /Interval ms must be between 10 and 100/.test(message)));
  assert.ok(bad.errors.some((message) => /ACK no delay/.test(message)));
  assert.equal(bad.overrides.mtu, null);
  assert.equal(bad.overrides.interval, null);
  assert.equal(bad.overrides.acknodelay, null);
  assert.equal(bad.overrides.sndwnd, null);
});

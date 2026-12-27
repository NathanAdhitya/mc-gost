// Static KCP override schema, presets, and pure value helpers.
// Kept free of DOM dependencies so it can be tested with node --test.
export const OVERRIDE_FIELDS = Object.freeze([
  Object.freeze({
    key: "mtu",
    label: "MTU",
    hint: "576–1500",
    kind: "int",
    min: 576,
    max: 1500,
    blankLabel: "server",
  }),
  Object.freeze({
    key: "sndwnd",
    label: "Send window",
    hint: "64–2048",
    kind: "int",
    min: 64,
    max: 2048,
    blankLabel: "server",
  }),
  Object.freeze({
    key: "rcvwnd",
    label: "Receive window",
    hint: "64–2048",
    kind: "int",
    min: 64,
    max: 2048,
    blankLabel: "server",
  }),
  Object.freeze({
    key: "nodelay",
    label: "No delay",
    hint: "0–1",
    kind: "int",
    min: 0,
    max: 1,
    blankLabel: "server",
  }),
  Object.freeze({
    key: "interval",
    label: "Interval ms",
    hint: "10–100",
    kind: "int",
    min: 10,
    max: 100,
    blankLabel: "server",
  }),
  Object.freeze({
    key: "resend",
    label: "Resend",
    hint: "0–2",
    kind: "int",
    min: 0,
    max: 2,
    blankLabel: "server",
  }),
  Object.freeze({
    key: "nc",
    label: "No congestion",
    hint: "0–1",
    kind: "int",
    min: 0,
    max: 1,
    blankLabel: "server",
  }),
  Object.freeze({
    key: "dscp",
    label: "DSCP",
    hint: "0–63",
    kind: "int",
    min: 0,
    max: 63,
    blankLabel: "server",
  }),
  Object.freeze({
    key: "acknodelay",
    label: "ACK no delay",
    hint: "",
    kind: "bool",
    blankLabel: "server",
  }),
]);

export const OVERRIDES_BY_KEY = Object.freeze(
  Object.fromEntries(OVERRIDE_FIELDS.map((field) => [field.key, field])),
);

export const OVERRIDE_ID_PREFIX = "ov-";

export function overrideControlId(fieldOrKey) {
  const key = typeof fieldOrKey === "string" ? fieldOrKey : fieldOrKey && fieldOrKey.key;
  if (!key) throw new Error("overrideControlId requires an override field or key");
  return `${OVERRIDE_ID_PREFIX}${key}`;
}

export const PRESETS = Object.freeze({
  default: Object.freeze({
    mtu: null,
    sndwnd: null,
    rcvwnd: null,
    nodelay: null,
    interval: null,
    resend: null,
    nc: null,
    dscp: null,
    acknodelay: null,
  }),
  lossy: Object.freeze({
    mtu: 1200,
    sndwnd: 1024,
    rcvwnd: 1024,
    nodelay: 0,
    interval: 40,
    resend: 2,
    nc: 1,
    dscp: 0,
    acknodelay: false,
  }),
  lowlatency: Object.freeze({
    mtu: 1400,
    sndwnd: 1024,
    rcvwnd: 1024,
    nodelay: 1,
    interval: 10,
    resend: 2,
    nc: 1,
    dscp: 0,
    acknodelay: true,
  }),
});

export function formatOverrideValue(value) {
  if (value === null || value === undefined) return "";
  if (typeof value === "boolean") return value ? "true" : "false";
  return String(value);
}

export function parseOverrideValue(field, raw) {
  if (!field || typeof field !== "object") {
    return { ok: false, error: "unknown override field" };
  }
  const label = field.label || field.key || "override";

  if (field.kind === "bool") {
    if (raw === null || raw === undefined) return { ok: true, value: null };
    if (raw === true || raw === "true") return { ok: true, value: true };
    if (raw === false || raw === "false") return { ok: true, value: false };
    if (typeof raw === "string" && raw.trim() === "") {
      return { ok: true, value: null };
    }
    return { ok: false, error: `${label} must be true, false, or blank` };
  }

  if (field.kind === "int") {
    if (raw === null || raw === undefined) return { ok: true, value: null };
    let value;
    if (typeof raw === "number") {
      if (!Number.isSafeInteger(raw)) {
        return { ok: false, error: `${label} must be a whole number` };
      }
      value = raw;
    } else {
      if (typeof raw !== "string") {
        return { ok: false, error: `${label} must be a whole number` };
      }
      const trimmed = raw.trim();
      if (trimmed === "") return { ok: true, value: null };
      if (!/^-?\d+$/.test(trimmed)) {
        return { ok: false, error: `${label} must be a whole number` };
      }
      value = Number(trimmed);
      if (!Number.isSafeInteger(value)) {
        return { ok: false, error: `${label} is out of range` };
      }
    }
    const hasMin = typeof field.min === "number";
    const hasMax = typeof field.max === "number";
    if ((hasMin && value < field.min) || (hasMax && value > field.max)) {
      if (hasMin && hasMax) {
        return { ok: false, error: `${label} must be between ${field.min} and ${field.max}` };
      }
      if (hasMin) {
        return { ok: false, error: `${label} must be at least ${field.min}` };
      }
      return { ok: false, error: `${label} must be at most ${field.max}` };
    }
    return { ok: true, value };
  }

  return { ok: false, error: `${label} has an unknown field kind` };
}

export function collectOverrides(values) {
  const source = values && typeof values === "object" ? values : {};
  const overrides = {};
  const errors = [];
  for (const field of OVERRIDE_FIELDS) {
    const parsed = parseOverrideValue(field, source[field.key]);
    if (parsed.ok) {
      overrides[field.key] = parsed.value;
    } else {
      overrides[field.key] = null;
      errors.push(parsed.error);
    }
  }
  return { overrides, errors };
}

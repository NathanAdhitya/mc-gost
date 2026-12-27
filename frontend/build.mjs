// Copies the static frontend and generated Wails bindings into the Go embed
// directory. No bundler, no network access.
//
// Normal mode stages into a sibling temp directory and swaps with a backup so
// a failed copy never leaves internal/ui/assets missing. `--check` compares the
// exact expected file list and bytes without modifying the destination.
import {
  chmodSync,
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  renameSync,
  rmSync,
  statSync,
} from "node:fs";
import { dirname, join, posix, resolve } from "node:path";
import { fileURLToPath } from "node:url";

export const ASSET_FILES = Object.freeze([
  "index.html",
  "app.js",
  "override-schema.js",
  "ui-utils.js",
  "style.css",
]);

const scriptDir = dirname(fileURLToPath(import.meta.url));
const defaultRoot = resolve(scriptDir, "..");

function listFiles(dir, prefix = "") {
  const entries = readdirSync(dir, { withFileTypes: true }).sort((a, b) =>
    a.name < b.name ? -1 : a.name > b.name ? 1 : 0,
  );
  const files = [];
  for (const entry of entries) {
    const rel = prefix ? `${prefix}/${entry.name}` : entry.name;
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      files.push(...listFiles(full, rel));
    } else if (entry.isFile()) {
      files.push(rel);
    } else {
      throw new Error(`unsupported entry in ${dir}: ${entry.name}`);
    }
  }
  return files;
}

function extractHtmlReferences(html) {
  const refs = [];
  const re = /\b(?:href|src)\s*=\s*["']([^"']+)["']/gi;
  let match;
  while ((match = re.exec(html))) refs.push(match[1]);
  return refs;
}

function extractJsImports(source) {
  const specifiers = [];
  const patterns = [
    /(?:^|\n)\s*import\s+(?:[^;]*?\sfrom\s*)?["']([^"']+)["']/g,
    /(?:^|\n)\s*export\s+[^;]*?\sfrom\s*["']([^"']+)["']/g,
    /\bimport\s*\(\s*["']([^"']+)["']\s*\)/g,
  ];
  for (const re of patterns) {
    let match;
    while ((match = re.exec(source))) specifiers.push(match[1]);
  }
  return Array.from(new Set(specifiers));
}

function resolveAssetReference(fromFile, reference, { importMode = false } = {}) {
  const value = String(reference || "").trim();
  if (!value || value.startsWith("#")) return null;
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(value) || value.startsWith("//")) {
    return importMode ? { error: "external imports are not allowed" } : null;
  }
  const clean = value.split("#")[0].split("?")[0].replace(/\\/g, "/");
  if (!clean) return null;
  if (importMode && !clean.startsWith(".") && !clean.startsWith("/")) {
    return { error: "import must be a relative path" };
  }
  let resolved;
  if (clean.startsWith("/")) {
    resolved = posix.normalize(clean.slice(1));
  } else {
    const dir = posix.dirname(fromFile);
    resolved = posix.normalize(posix.join(dir === "." ? "" : dir, clean));
  }
  if (!resolved || resolved === "." || resolved === ".." || resolved.startsWith("../")) {
    return { error: "path escapes the asset root" };
  }
  return { path: resolved };
}

function validateReferences(frontendDir, bindingFiles) {
  const expected = new Set([
    ...ASSET_FILES,
    ...bindingFiles.map((rel) => `bindings/${rel}`),
  ]);
  const errors = [];

  const html = readFileSync(join(frontendDir, "index.html"), "utf8");
  for (const ref of extractHtmlReferences(html)) {
    const resolved = resolveAssetReference("index.html", ref);
    if (!resolved) continue;
    if (resolved.error) {
      errors.push(`index.html reference ${ref}: ${resolved.error}`);
    } else if (!expected.has(resolved.path)) {
      errors.push(`index.html references unlisted asset: ${ref}`);
    }
  }

  for (const file of ASSET_FILES) {
    if (!file.endsWith(".js") && !file.endsWith(".mjs")) continue;
    const source = readFileSync(join(frontendDir, file), "utf8");
    for (const specifier of extractJsImports(source)) {
      const resolved = resolveAssetReference(file, specifier, { importMode: true });
      if (!resolved || resolved.error) {
        errors.push(`${file} import ${specifier}: ${resolved ? resolved.error : "invalid"}`);
      } else if (!expected.has(resolved.path)) {
        errors.push(`${file} imports unlisted asset: ${specifier}`);
      }
    }
  }

  if (errors.length > 0) {
    throw new Error(`invalid frontend references:\n  ${errors.join("\n  ")}`);
  }
}

function validateSources(frontendDir) {
  const errors = [];
  for (const file of ASSET_FILES) {
    const full = join(frontendDir, file);
    let st = null;
    try {
      st = statSync(full);
    } catch {
      errors.push(`missing frontend source: ${file}`);
      continue;
    }
    if (!st.isFile()) errors.push(`frontend source is not a file: ${file}`);
  }

  const bindingsDir = join(frontendDir, "bindings");
  let bindingFiles = [];
  let bindingsStat = null;
  try {
    bindingsStat = statSync(bindingsDir);
  } catch {
    errors.push("missing frontend bindings directory: bindings");
  }
  if (bindingsStat) {
    if (!bindingsStat.isDirectory()) {
      errors.push("frontend bindings is not a directory: bindings");
    } else {
      try {
        bindingFiles = listFiles(bindingsDir);
        if (bindingFiles.length === 0) {
          errors.push("frontend bindings directory is empty: bindings");
        }
      } catch (err) {
        errors.push(`cannot read frontend bindings: ${err && err.message ? err.message : err}`);
      }
    }
  }

  if (errors.length > 0) {
    throw new Error(`invalid frontend sources:\n  ${errors.join("\n  ")}`);
  }
  validateReferences(frontendDir, bindingFiles);
  return bindingFiles;
}

function expectedAssetMap(frontendDir) {
  const bindingFiles = validateSources(frontendDir);
  const files = new Map();
  try {
    for (const file of ASSET_FILES) {
      files.set(file, readFileSync(join(frontendDir, file)));
    }
    for (const rel of bindingFiles) {
      files.set(`bindings/${rel}`, readFileSync(join(frontendDir, "bindings", rel)));
    }
  } catch (err) {
    throw new Error(`cannot read frontend source: ${err && err.message ? err.message : err}`);
  }
  return files;
}

function removeBestEffort(dir, label) {
  if (!dir) return;
  try {
    rmSync(dir, { recursive: true, force: true });
  } catch (err) {
    console.warn(
      `warning: could not remove ${label} ${dir}: ${err && err.message ? err.message : err}`,
    );
  }
}

export function buildAssets({ root = defaultRoot } = {}) {
  const frontendDir = join(root, "frontend");
  const outDir = join(root, "internal", "ui", "assets");
  const parent = dirname(outDir);

  // Validate every source, binding, and reference before touching the destination.
  validateSources(frontendDir);

  mkdirSync(parent, { recursive: true });
  let stageDir = null;
  let backupDir = null;
  let installed = false;
  let copied = [];
  try {
    stageDir = mkdtempSync(join(parent, ".assets-stage-"));
    chmodSync(stageDir, 0o755);
    for (const file of ASSET_FILES) {
      cpSync(join(frontendDir, file), join(stageDir, file));
      copied.push(file);
    }
    cpSync(join(frontendDir, "bindings"), join(stageDir, "bindings"), { recursive: true });
    copied.push(...listFiles(join(stageDir, "bindings")).map((rel) => `bindings/${rel}`));

    if (existsSync(outDir)) {
      backupDir = join(
        parent,
        `.assets-backup-${process.pid}-${Date.now()}-${Math.random().toString(36).slice(2)}`,
      );
      renameSync(outDir, backupDir);
    }
    try {
      renameSync(stageDir, outDir);
      stageDir = null;
      installed = true;
    } catch (swapErr) {
      if (backupDir) {
        try {
          renameSync(backupDir, outDir);
          backupDir = null;
        } catch (restoreErr) {
          throw new Error(
            `failed to install frontend assets (${swapErr.message}); ` +
              `failed to restore backup ${backupDir} (${restoreErr.message})`,
          );
        }
      }
      throw swapErr;
    }
    if (backupDir) {
      const oldBackup = backupDir;
      backupDir = null;
      removeBestEffort(oldBackup, "frontend asset backup");
    }
    return { outDir, files: copied.sort() };
  } finally {
    if (stageDir) removeBestEffort(stageDir, "frontend asset staging directory");
    if (installed && backupDir) {
      const oldBackup = backupDir;
      backupDir = null;
      removeBestEffort(oldBackup, "frontend asset backup");
    }
  }
}

export function checkAssets({ root = defaultRoot } = {}) {
  const frontendDir = join(root, "frontend");
  const outDir = join(root, "internal", "ui", "assets");
  const expected = expectedAssetMap(frontendDir);

  const missing = [];
  const extra = [];
  const changed = [];
  let actualFiles = [];

  let outStats = null;
  try {
    outStats = statSync(outDir);
  } catch {
    outStats = null;
  }
  if (!outStats || !outStats.isDirectory()) {
    return {
      ok: false,
      missing: Array.from(expected.keys()).sort(),
      extra,
      changed,
      message: `destination missing: ${outDir}`,
    };
  }

  try {
    actualFiles = listFiles(outDir);
  } catch (err) {
    throw new Error(`cannot read destination assets: ${err && err.message ? err.message : err}`);
  }
  const actualSet = new Set(actualFiles);
  for (const rel of Array.from(expected.keys()).sort()) {
    if (!actualSet.has(rel)) {
      missing.push(rel);
      continue;
    }
    const expectedBytes = expected.get(rel);
    const actualBytes = readFileSync(join(outDir, rel));
    if (expectedBytes.length !== actualBytes.length || !expectedBytes.equals(actualBytes)) {
      changed.push(rel);
    }
  }
  for (const rel of actualFiles.sort()) {
    if (!expected.has(rel)) extra.push(rel);
  }

  const ok = missing.length === 0 && extra.length === 0 && changed.length === 0;
  return { ok, missing, extra, changed, message: ok ? "frontend assets match source" : "frontend assets out of date" };
}

function parseArgs(argv) {
  let check = false;
  for (const arg of argv) {
    if (arg === "--check") {
      check = true;
    } else if (arg === "--help" || arg === "-h") {
      return { help: true, check: false };
    } else {
      throw new Error(`unknown argument: ${arg}`);
    }
  }
  return { help: false, check };
}

function main(argv = process.argv.slice(2)) {
  try {
    const opts = parseArgs(argv);
    if (opts.help) {
      console.log("Usage: node build.mjs [--check]");
      return;
    }
    if (opts.check) {
      const result = checkAssets();
      if (!result.ok) {
        console.error(result.message);
        if (result.missing.length) console.error(`  missing: ${result.missing.join(", ")}`);
        if (result.extra.length) console.error(`  extra: ${result.extra.join(", ")}`);
        if (result.changed.length) console.error(`  differs: ${result.changed.join(", ")}`);
        process.exitCode = 1;
        return;
      }
      console.log(result.message);
      return;
    }
    const result = buildAssets();
    console.log("frontend copied to", result.outDir);
  } catch (err) {
    console.error(`frontend build failed: ${err && err.message ? err.message : err}`);
    process.exitCode = 1;
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main();
}

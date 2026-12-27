import test from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { ASSET_FILES, buildAssets, checkAssets } from "./build.mjs";

const buildScript = join(dirname(fileURLToPath(import.meta.url)), "build.mjs");

function makeWorkspace({ missingSource = null, missingBindings = false } = {}) {
  const root = mkdtempSync(join(tmpdir(), "mc-gost-build-test-"));
  const frontend = join(root, "frontend");
  mkdirSync(frontend, { recursive: true });
  for (const file of ASSET_FILES) {
    if (file === missingSource) continue;
    writeFileSync(join(frontend, file), `source:${file}\n`);
  }
  if (!missingBindings) {
    const bindingDir = join(frontend, "bindings", "mc-gost", "internal", "ui");
    mkdirSync(bindingDir, { recursive: true });
    writeFileSync(join(bindingDir, "index.js"), "export const Service = {};\n");
  }
  mkdirSync(join(root, "internal", "ui"), { recursive: true });
  return root;
}

function listTree(dir, prefix = "") {
  const out = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const rel = prefix ? `${prefix}/${entry.name}` : entry.name;
    if (entry.isDirectory()) out.push(...listTree(join(dir, entry.name), rel));
    else out.push(rel);
  }
  return out.sort();
}

test("build stages, swaps, cleans temp dirs, and check verifies exact bytes", (t) => {
  const root = makeWorkspace();
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const outDir = join(root, "internal", "ui", "assets");
  mkdirSync(outDir, { recursive: true });
  writeFileSync(join(outDir, "stale.txt"), "old");

  const result = buildAssets({ root });
  assert.equal(result.outDir, outDir);
  assert.ok(result.files.includes("override-schema.js"));
  assert.ok(result.files.includes("ui-utils.js"));
  assert.ok(result.files.includes("bindings/mc-gost/internal/ui/index.js"));
  assert.deepEqual(listTree(outDir), result.files);
  assert.equal(readFileSync(join(outDir, "app.js"), "utf8"), "source:app.js\n");

  const uiEntries = readdirSync(join(root, "internal", "ui"));
  assert.deepEqual(uiEntries, ["assets"]);
  assert.equal(checkAssets({ root }).ok, true);

  // Drift, missing, and extra files are all reported without modifying assets.
  writeFileSync(join(outDir, "app.js"), "changed");
  writeFileSync(join(outDir, "extra.txt"), "extra");
  rmSync(join(outDir, "style.css"));
  const before = listTree(outDir);
  const drift = checkAssets({ root });
  assert.equal(drift.ok, false);
  assert.deepEqual(drift.changed, ["app.js"]);
  assert.deepEqual(drift.missing, ["style.css"]);
  assert.deepEqual(drift.extra, ["extra.txt"]);
  assert.deepEqual(listTree(outDir), before);
});

test("missing source or bindings fail before touching the existing destination", (t) => {
  for (const options of [{ missingSource: "app.js" }, { missingBindings: true }]) {
    const root = makeWorkspace(options);
    t.after(() => rmSync(root, { recursive: true, force: true }));
    const assetsDir = join(root, "internal", "ui", "assets");
    mkdirSync(assetsDir, { recursive: true });
    writeFileSync(join(assetsDir, "keep.txt"), "keep");

    assert.throws(() => buildAssets({ root }), /invalid frontend sources/);
    assert.deepEqual(readdirSync(assetsDir), ["keep.txt"]);
    assert.equal(readFileSync(join(assetsDir, "keep.txt"), "utf8"), "keep");
    assert.deepEqual(readdirSync(join(root, "internal", "ui")), ["assets"]);
  }
});

test("index references and JS imports must stay in the expected asset set", (t) => {
  const root = makeWorkspace();
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const frontend = join(root, "frontend");

  writeFileSync(join(frontend, "index.html"), '<link rel="stylesheet" href="extra.css">\n');
  assert.throws(() => buildAssets({ root }), /index\.html references unlisted asset: extra\.css/);
  assert.deepEqual(readdirSync(join(root, "internal", "ui")), []);

  writeFileSync(
    join(frontend, "index.html"),
    '<link rel="stylesheet" href="style.css">\n<script type="module" src="app.js"></script>\n',
  );
  writeFileSync(join(frontend, "extra.js"), "export const extra = 1;\n");
  writeFileSync(join(frontend, "app.js"), 'import { extra } from "./extra.js";\n');
  assert.throws(() => buildAssets({ root }), /app\.js imports unlisted asset: \.\/extra\.js/);
  assert.throws(() => checkAssets({ root }), /app\.js imports unlisted asset: \.\/extra\.js/);

  writeFileSync(
    join(frontend, "app.js"),
    'import { OVERRIDE_FIELDS } from "./override-schema.js";\nexport { OVERRIDE_FIELDS };\n',
  );
  assert.doesNotThrow(() => buildAssets({ root }));
  assert.equal(checkAssets({ root }).ok, true);
});

test("--check CLI exits nonzero on missing, drift, and extra; zero when current", (t) => {
  const root = makeWorkspace();
  t.after(() => rmSync(root, { recursive: true, force: true }));
  copyFileSync(buildScript, join(root, "frontend", "build.mjs"));
  const cli = join(root, "frontend", "build.mjs");
  const run = (args) =>
    spawnSync(process.execPath, [cli, ...args], { cwd: root, encoding: "utf8" });

  let res = run(["--check"]);
  assert.notEqual(res.status, 0);
  assert.match(res.stderr, /destination missing/);

  res = run([]);
  assert.equal(res.status, 0, res.stderr);
  res = run(["--check"]);
  assert.equal(res.status, 0, res.stderr);

  writeFileSync(join(root, "internal", "ui", "assets", "extra.txt"), "extra");
  res = run(["--check"]);
  assert.notEqual(res.status, 0);
  assert.match(res.stderr, /extra: extra\.txt/);

  res = run(["--bogus"]);
  assert.notEqual(res.status, 0);
  assert.match(res.stderr, /unknown argument/);
});

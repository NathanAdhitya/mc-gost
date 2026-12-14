// Copies the static frontend and generated Wails bindings into the Go embed
// directory. No bundler, no network access.
import { cpSync, mkdirSync, rmSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const out = join(here, "..", "internal", "ui", "assets");

rmSync(out, { recursive: true, force: true });
mkdirSync(out, { recursive: true });
for (const file of ["index.html", "app.js", "style.css"]) {
  cpSync(join(here, file), join(out, file));
}
cpSync(join(here, "bindings"), join(out, "bindings"), { recursive: true });
console.log("frontend copied to", out);

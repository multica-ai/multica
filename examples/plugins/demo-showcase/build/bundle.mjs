#!/usr/bin/env node
// Demo Showcase bundler.
//
// A surface entry must be ONE classic script: no import/export, no top-level
// await, no module graph (the host inlines it into the surface document). That
// is the whole reason this script exists, and the whole reason it is ~30 lines:
// it concatenates the shared bridge client with one surface's own code and
// writes the single-file result the manifest points at. No dependency tree, no
// transpilation — the same choice the other examples make when they inline the
// bridge client, just factored so both surfaces share one copy of it.
//
//   node build/bundle.mjs
//
// Sources:   ui/src/bridge.js   (shared client, mirrors @multica/plugin-sdk)
//            ui/src/panel.js    (issue_panel surface)
//            ui/src/page.js     (page surface)
// Outputs:   ui/dist/panel.js   (what the manifest ships)
//            ui/dist/page.js

import { readFile, mkdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const pluginDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const src = (name) => path.join(pluginDir, "ui", "src", name);
const dist = (name) => path.join(pluginDir, "ui", "dist", name);

const bridge = await readFile(src("bridge.js"), "utf8");

for (const name of ["panel", "page"]) {
  const surface = await readFile(src(`${name}.js`), "utf8");
  const bundle = [
    `// GENERATED FILE — do not edit. Source: ui/src/${name}.js (+ shared ui/src/bridge.js).`,
    "// Rebuild with `node build/bundle.mjs`. A surface entry must be one classic",
    "// script, so the bridge client is concatenated in front of the surface code.",
    "",
    bridge.trimEnd(),
    "",
    surface.trimEnd(),
    "",
  ].join("\n");
  await mkdir(path.dirname(dist(`${name}.js`)), { recursive: true });
  await writeFile(dist(`${name}.js`), bundle, "utf8");
  console.log(`wrote ui/dist/${name}.js (${bundle.length} bytes)`);
}

// Guard the contract at build time too: publish rejects module syntax, and
// failing here names the offending source instead of the bundle.
for (const name of ["panel", "page"]) {
  const bundle = await readFile(dist(`${name}.js`), "utf8");
  for (const [pattern, why] of [
    [/^\s*import\s[\s{(]/m, "top-level import"],
    [/^\s*export\s/m, "top-level export"],
    [/import\.meta\b/, "import.meta"],
  ]) {
    if (pattern.test(bundle)) {
      console.error(`ui/dist/${name}.js contains ${why}; a surface must be a classic script.`);
      process.exitCode = 1;
    }
  }
}

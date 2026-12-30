// Run from frontend/. Count the minified modules loaded before first use,
// following static imports only and counting shared chunks once per window.
import { build } from "vite";

const result = await build({ logLevel: "error", build: { write: false, manifest: true } });
const output = Array.isArray(result) ? result.flatMap(item => item.output) : result.output;
const files = new Map(output.map(item => [item.fileName, item]));
const manifest = JSON.parse(files.get(".vite/manifest.json").source);

function footprint(...roots) {
  const seen = new Set();
  let js = 0, css = 0;
  function visit(key) {
    const mod = manifest[key];
    if (seen.has(mod.file)) return;
    seen.add(mod.file);
    js += Buffer.byteLength(files.get(mod.file).code);
    for (const style of mod.css ?? []) {
      if (seen.has(style)) continue;
      seen.add(style);
      css += Buffer.byteLength(files.get(style).source);
    }
    for (const dependency of mod.imports ?? []) visit(dependency);
  }
  visit("index.html");
  roots.forEach(visit);
  return { js, css };
}

const windows = {
  files: ["src/MainWindow.vue", "src/App.vue"],
  shortcut: ["src/MainWindow.vue"],
  menu: ["src/MenuBarWindow.vue"],
  dock: ["src/EdgeDockWindow.vue"],
  player: ["src/PlayerWindow.vue"],
};
const report = {};
for (const [name, entries] of Object.entries(windows)) {
  const { js, css } = footprint(...entries);
  // Report the largest single translated startup, never the sum of all languages.
  const translated = ["tw", "en", "ja", "ko"].map(field => footprint(...entries, `src/locales/index.ts?lang=${field}`).js);
  report[name] = { sourceLocaleJS: js, translatedJS: Math.max(...translated), css };
}
console.table(report);

import { spawnSync } from "node:child_process";
import { readFile, readdir, writeFile } from "node:fs/promises";
import { brotliCompressSync, constants, gzipSync } from "node:zlib";

// The Web UI has its own release sequence. Identical exports must report the same version.
const otaLabel = (await readFile("ota-version.json", "utf8")).trim();
if (!/^[1-9]\d{0,8}$/.test(otaLabel)) throw new Error("Invalid OTA version");

const result = spawnSync(process.execPath, ["node_modules/expo/bin/cli", "export", "--platform", "web", "--output-dir", "dist"], {
  stdio: "inherit",
  env: { ...process.env, EXPO_NO_TELEMETRY: "1" },
});
if (result.error) throw result.error;
if (result.status !== 0) process.exit(result.status ?? 1);

// A standby Hub may serve the app directly, without a compressing proxy.
const scripts = "dist/_expo/static/js/web";
for (const file of await readdir(scripts)) {
  if (!file.endsWith(".js")) continue;
  const path = `${scripts}/${file}`;
  const body = await readFile(path);
  await writeFile(path + ".gz", gzipSync(body, { level: 9 }));
  await writeFile(path + ".br", brotliCompressSync(body, {
    params: { [constants.BROTLI_PARAM_MODE]: constants.BROTLI_MODE_TEXT },
  }));
}

// Include the same startup check for already-installed Harmony shells.
const ota = await readFile("../harmony/entry/src/main/resources/rawfile/harmony-ota.js", "utf8");
const filename = "dist/index.html";
const html = await readFile(filename, "utf8");
// Ship the standby bootstrap with the small, parser-blocking theme script
// so that a cold start doesn't need another round trip through the relay.
const launch = await readFile("scripts/standby-launch.js", "utf8");
const theme = await readFile("public/appearance.js", "utf8");
await writeFile("dist/appearance.js", launch + "\n" + theme + "\n;" + ota);
const viewport = '<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">';
const withViewport = /<meta[^>]*name=["']viewport["'][^>]*>/i.test(html)
  ? html.replace(/<meta[^>]*name=["']viewport["'][^>]*>/i, viewport)
  : html.replace("</head>", `${viewport}</head>`);
await writeFile(filename, withViewport
  .replace("</head>", `<meta name="agenttether-ota" content="${otaLabel}"></head>`)
  .replace(/<html(?![^>]*\blang=)([^>]*)>/i, '<html lang="en"$1>')
  .replace("</head>", '<meta name="theme-color" content="#f4f6f2"><script src="/appearance.js?v=2"></script><link rel="icon" href="/icon.svg" type="image/svg+xml"><link rel="manifest" href="/manifest.webmanifest"><link rel="stylesheet" href="/app.css?v=4"></head>'));

// These readers run only inside a sandboxed report, outside the app bundle.
const { build } = await import("esbuild");
await build({
  entryPoints: ["scripts/document-viewer.js"], bundle: true, minify: true,
  format: "iife", target: "es2022", outfile: "dist/document-viewer.js",
  define: { "import.meta.url": "document.currentScript.src" },
});

import { spawnSync } from "node:child_process";
import { readFile, writeFile } from "node:fs/promises";

const result = spawnSync(process.execPath, ["node_modules/expo/bin/cli", "export", "--platform", "web", "--output-dir", "dist"], {
  stdio: "inherit",
  env: { ...process.env, EXPO_NO_TELEMETRY: "1" },
});
if (result.error) throw result.error;
if (result.status !== 0) process.exit(result.status ?? 1);

const filename = "dist/index.html";
const html = await readFile(filename, "utf8");
const viewport = '<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">';
const withViewport = /<meta[^>]*name=["']viewport["'][^>]*>/i.test(html)
  ? html.replace(/<meta[^>]*name=["']viewport["'][^>]*>/i, viewport)
  : html.replace("</head>", `${viewport}</head>`);
await writeFile(filename, withViewport
  .replace(/<html(?![^>]*\blang=)([^>]*)>/i, '<html lang="en"$1>')
  .replace("</head>", '<meta name="theme-color" content="#f4f6f2"><script src="/appearance.js"></script><link rel="icon" href="/icon.svg" type="image/svg+xml"><link rel="manifest" href="/manifest.webmanifest"><link rel="stylesheet" href="/app.css?v=4"></head>'));

// These readers run only inside a sandboxed report, outside the app bundle.
const { build } = await import("esbuild");
await build({
  entryPoints: ["scripts/document-viewer.js"], bundle: true, minify: true,
  format: "iife", target: "es2022", outfile: "dist/document-viewer.js",
  define: { "import.meta.url": "document.currentScript.src" },
});

import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const SCRIPT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "stage-web-shell");

function runStage(env) {
  return execFileSync(process.execPath, [SCRIPT], {
    env: { ...process.env, ...env },
    encoding: "utf8",
  });
}

test("stage-web-shell injects <base href=\"/\"> first in <head>, stages .br only, and injects transcript hints", (t) => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "dex-stage-web-shell-"));
  t.after(() => fs.rmSync(tmp, { recursive: true, force: true }));

  const nsgoWeb = path.join(tmp, "nsgo-web");
  const transcript = path.join(tmp, "transcript");
  const out = path.join(tmp, "out");
  fs.mkdirSync(nsgoWeb, { recursive: true });
  fs.mkdirSync(path.join(transcript, "assets"), { recursive: true });
  fs.mkdirSync(out, { recursive: true });
  fs.writeFileSync(path.join(out, ".gitkeep"), "");

  fs.writeFileSync(path.join(nsgoWeb, "app.0123456789.wasm"), "\x00asm\x01\x00\x00\x00raw");
  fs.writeFileSync(path.join(nsgoWeb, "app.0123456789.wasm.br"), "br-wasm-bytes");
  fs.writeFileSync(path.join(nsgoWeb, "app.0123456789.wasm.gz"), "gz-wasm-bytes");
  fs.writeFileSync(path.join(nsgoWeb, "app.0123456789.wasm.gzip"), "gzip-wasm-bytes");
  fs.writeFileSync(path.join(nsgoWeb, "nsgo.abcdef0123.js"), "console.log('nsgo');");
  fs.writeFileSync(path.join(nsgoWeb, "manifest.webmanifest"), '{"name":"Dex"}');
  fs.writeFileSync(
    path.join(nsgoWeb, "index.html"),
    '<!doctype html><html><head>\n<meta charset="utf-8">\n<link rel="icon" href="icon.0123456789.png">\n<link rel="manifest" href="manifest.webmanifest">\n<link rel="preload" href="app.0123456789.wasm" as="fetch" type="application/wasm">\n<script src="wasm_exec.0123456789.js"></script>\n</head><body></body></html>',
  );
  fs.writeFileSync(
    path.join(transcript, "manifest.json"),
    JSON.stringify({
      "transcript-embed.html": {
        file: "assets/transcript-embed-Ab12Cd34.js",
        isEntry: true,
        css: ["assets/transcript-embed-Ef56Gh78.css"],
      },
      "transcript-document.css": {
        file: "assets/transcript-document-Ij90Kl12.css",
      },
    }),
  );

  runStage({
    DEX_NSGO_WEB_DIR: nsgoWeb,
    DEX_TRANSCRIPT_DIST: transcript,
    DEX_WEB_SHELL_OUT: out,
  });

  // Only .wasm.br (no raw .wasm, .gz, .gzip), precompressed text assets, and .gitkeep preserved.
  const entries = fs.readdirSync(out).sort();
  assert.deepEqual(entries, [
    ".gitkeep",
    "app.0123456789.wasm.br",
    "index.html",
    "manifest.webmanifest.br",
    "nsgo.abcdef0123.js.br",
  ]);

  const html = fs.readFileSync(path.join(out, "index.html"), "utf8");
  const headIdx = html.indexOf("<head>");
  const baseIdx = html.indexOf('<base href="/">');
  const firstLinkIdx = html.indexOf("<link ");
  const firstScriptIdx = html.indexOf("<script ");
  assert.ok(baseIdx > headIdx, "expected <base href=\"/\"> after <head>");
  assert.ok(baseIdx < firstLinkIdx, "expected <base href=\"/\"> before any <link> tag");
  assert.ok(baseIdx < firstScriptIdx, "expected <base href=\"/\"> before any <script> tag");

  assert.ok(html.includes('<link rel="stylesheet" href="/transcript/assets/transcript-document-Ij90Kl12.css">'));
  assert.ok(html.includes('<link rel="preload" href="/transcript/assets/transcript-embed-Ef56Gh78.css" as="style">'));
  assert.ok(html.includes('<meta name="dex-transcript-css" content="/transcript/assets/transcript-embed-Ef56Gh78.css">'));
  assert.ok(html.includes('<link rel="modulepreload" href="/transcript/assets/transcript-embed-Ab12Cd34.js" fetchpriority="high">'));
  assert.ok(html.includes('<meta name="dex-transcript-entry" content="/transcript/assets/transcript-embed-Ab12Cd34.js">'));
});

test("stage-web-shell does not duplicate an existing <base> tag and injects <base> even without transcript dist", (t) => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "dex-stage-web-shell-base-"));
  t.after(() => fs.rmSync(tmp, { recursive: true, force: true }));

  const nsgoWeb = path.join(tmp, "nsgo-web");
  const out = path.join(tmp, "out");
  fs.mkdirSync(nsgoWeb, { recursive: true });
  fs.mkdirSync(out, { recursive: true });

  fs.writeFileSync(
    path.join(nsgoWeb, "index.html"),
    '<!doctype html><html><head><base href="/custom/"><link rel="preload" href="app.wasm" as="fetch"></head><body></body></html>',
  );
  runStage({
    DEX_NSGO_WEB_DIR: nsgoWeb,
    DEX_TRANSCRIPT_DIST: path.join(tmp, "missing-transcript"),
    DEX_WEB_SHELL_OUT: out,
  });
  const htmlExisting = fs.readFileSync(path.join(out, "index.html"), "utf8");
  assert.equal((htmlExisting.match(/<base\b/gi) ?? []).length, 1);
  assert.ok(htmlExisting.includes('<base href="/custom/">'));

  fs.writeFileSync(
    path.join(nsgoWeb, "index.html"),
    '<!doctype html><html><head><link rel="preload" href="app.wasm" as="fetch"></head><body></body></html>',
  );
  runStage({
    DEX_NSGO_WEB_DIR: nsgoWeb,
    DEX_TRANSCRIPT_DIST: path.join(tmp, "missing-transcript"),
    DEX_WEB_SHELL_OUT: out,
  });
  const htmlNoTranscript = fs.readFileSync(path.join(out, "index.html"), "utf8");
  assert.ok(htmlNoTranscript.indexOf('<base href="/">') < htmlNoTranscript.indexOf("<link "));
});

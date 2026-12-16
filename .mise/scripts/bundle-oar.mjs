import { execFileSync } from "node:child_process";
import { globSync, readFileSync, readdirSync, renameSync, writeFileSync } from "node:fs";
import { gzipSync } from "node:zlib";

const read = (file) => readFileSync(file, "utf8");

// The version and Cursor SDK probes both read the CLI manifest at startup.
for (const file of ["packages/cli/dist/index.js", "packages/cli/dist/runtimes.js"]) {
  writeFileSync(file, read(file).replace(
    'readFileSync(new URL("../package.json", import.meta.url), "utf8")',
    () => JSON.stringify(read("packages/cli/package.json")),
  ));
}

// Pi falls back to in-process image resizing when its worker is absent.
// Keep Photon's WASM in the bundle and leave pnpm's hard links intact.
const [photon] = globSync("node_modules/.pnpm/*/node_modules/@silvia-odwyer/photon-node");
const entry = photon + "/photon_rs.js";
const wasm = readFileSync(photon + "/photon_rs_bg.wasm", "base64");
const loader = "require('fs').readFileSync(path)";
if (!read(entry).includes(loader)) throw new Error("Photon WASM loader changed");
writeFileSync(entry + ".tmp", read(entry).replace(loader, `Buffer.from("${wasm}", "base64")`));
renameSync(entry + ".tmp", entry);

execFileSync("bun", [
  "build", "packages/cli/dist/index.js", "--target=node", "--minify",
  "--metafile=meta.json", "--outfile=../oar.mjs",
], { stdio: "inherit" });

// Keep the upstream notices with the code in each Go binary.
const notices = [read("NOTICE"), read("LICENSE"), read("packages/oar/assets/brands/NOTICE.md")];
const packages = new Set();
for (const path of Object.keys(JSON.parse(read("meta.json")).inputs)) {
  const dir = path.match(/^.*node_modules\/(?:@[^/]+\/)?[^/]+/)?.[0];
  if (dir) packages.add(dir);
}
for (const dir of [...packages].sort()) {
  const { name, version, license } = JSON.parse(read(dir + "/package.json"));
  notices.push(`${name}@${version} (${license})`);
  for (const file of readdirSync(dir).sort()) {
    if (/^(licen[cs]e|notice)(\.(txt|md))?$/i.test(file)) notices.push(read(dir + "/" + file));
  }
}

// Bun emits absolute CommonJS filenames. Remove the random build directory.
const bundle = read("../oar.mjs").replaceAll(process.cwd(), "/oar");
const source = bundle + "\n/*\n" + notices.join("\n").replaceAll("*/", "* /") + "\n*/\n";
writeFileSync("../oar.mjs", source);
writeFileSync("../oar.mjs.gz", gzipSync(source, { level: 9 }));

import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

const dir = path.dirname(fileURLToPath(import.meta.url));
const entry = path.join(dir, "src/index.ts");
const outFile = process.argv[2] ?? path.join(dir, "dist/dex-oar.mjs");
const compile = process.argv.includes("--compile");

const optionalStubPlugin = {
  name: "stub-optional-oar-deps",
  setup(build) {
    // @botiverse/oar's root entry re-exports piRuntime (which statically imports
    // @earendil-works/pi-coding-agent) without sideEffects:false. Stubbing the
    // optional SDK packages keeps the bundle self-contained for all other runtimes.
    const optionalFilter = /^(@botiverse\/bottega|@earendil-works\/pi-ai|@earendil-works\/pi-coding-agent)(\/.*)?$/;
    build.onResolve({ filter: optionalFilter }, (args) => ({
      path: args.path,
      namespace: "oar-optional-stub",
    }));
    build.onLoad({ filter: /.*/, namespace: "oar-optional-stub" }, (args) => {
      const msg = JSON.stringify(`Optional dependency ${args.path} is not bundled in dex-oar`);
      return {
        contents: `
          const fail = () => { throw new Error(${msg}); };
          export const getAgentDir = fail;
          export const ModelRuntime = { create: fail };
          export const SettingsManager = { create: fail };
          export const SessionManager = {};
          export const createAgentSessionServices = fail;
          export const getSupportedThinkingLevels = fail;
          export const isContextOverflow = fail;
          export default {};
        `,
        loader: "js",
      };
    });
  },
};

const result = await Bun.build({
  entrypoints: [entry],
  target: "node",
  format: "esm",
  minify: true,
  plugins: [optionalStubPlugin],
  ...(compile ? { compile: { outfile: outFile } } : { outdir: path.dirname(outFile), naming: path.basename(outFile) }),
});

if (!result.success) {
  for (const log of result.logs) {
    console.error(log);
  }
  process.exit(1);
}
const sizes = result.outputs.map((o) => `${(o.size / 1024).toFixed(1)} KB`).join(", ");
if (compile) {
  console.log(`Built ${outFile} (${sizes})`);
} else {
  const gzFile = `${outFile}.gz`;
  const gz = gzipSync(readFileSync(outFile), { level: 9 });
  writeFileSync(gzFile, gz);
  console.log(`Built ${outFile} (${sizes}) and ${gzFile} (${(gz.length / 1024).toFixed(1)} KB)`);
}

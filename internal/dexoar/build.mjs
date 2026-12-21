import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

const dir = path.dirname(fileURLToPath(import.meta.url));
const entry = path.join(dir, "src/index.ts");
const outFile = process.argv[2] ?? path.join(dir, "dist/dex-oar.mjs");

const piCodingAgentDir = path.resolve(dir, "node_modules/@earendil-works/pi-coding-agent");
const piAiDir = path.resolve(dir, "node_modules/@earendil-works/pi-ai");
const oarVersion = JSON.parse(
  readFileSync(path.resolve(dir, "node_modules/@botiverse/oar/package.json"), "utf8"),
).version;

const optionalStubPlugin = {
  name: "stub-optional-oar-deps",
  setup(build) {
    // Pi runs via standalone RPC subprocess (`pi --mode rpc`), so only its
    // pure-JS host helpers (session lookup, settings, package checks, version,
    // thinking levels, overflow) are bundled. Heavy in-process SDK exports,
    // bottega, and unused subpaths stay stubbed.
    const piCodingAgentFilter = /^@earendil-works\/pi-coding-agent$/;
    const piAiFilter = /^@earendil-works\/pi-ai$/;
    const stubFilter =
      /^(@botiverse\/bottega(\/.*)?|@earendil-works\/pi-ai\/(bun-oauth|lazy-bedrock-provider)|@earendil-works\/pi-coding-agent\/rpc-entry)$/;

    build.onResolve({ filter: piCodingAgentFilter }, () => ({
      path: "pi-coding-agent-rpc-facade",
      namespace: "oar-pi-facade",
    }));
    build.onResolve({ filter: piAiFilter }, () => ({
      path: "pi-ai-rpc-facade",
      namespace: "oar-pi-facade",
    }));
    build.onResolve({ filter: stubFilter }, (args) => ({
      path: args.path,
      namespace: "oar-optional-stub",
    }));

    build.onLoad({ filter: /^pi-coding-agent-rpc-facade$/, namespace: "oar-pi-facade" }, () => {
      const fail = () =>
        `const fail = () => { throw new Error("In-process Pi SDK is not bundled in dex-oar; use Pi RPC subprocess mode"); };`;
      return {
        contents: `
          export { SessionManager } from ${JSON.stringify(path.join(piCodingAgentDir, "dist/core/session-manager.js"))};
          export { SettingsManager } from ${JSON.stringify(path.join(piCodingAgentDir, "dist/core/settings-manager.js"))};
          export { DefaultPackageManager } from ${JSON.stringify(path.join(piCodingAgentDir, "dist/core/package-manager.js"))};
          export { getAgentDir } from ${JSON.stringify(path.join(piCodingAgentDir, "dist/config.js"))};
          ${fail()}
          export const ModelRuntime = { create: fail };
          export const ModelRegistry = fail;
          export const resolveCliModel = fail;
          export const createAgentSessionServices = fail;
          export const defineTool = fail;
          export const createBashToolDefinition = fail;
          export const initTheme = fail;
          export default {};
        `,
        loader: "js",
      };
    });

    build.onLoad({ filter: /^pi-ai-rpc-facade$/, namespace: "oar-pi-facade" }, () => ({
      contents: `
        export { getSupportedThinkingLevels } from ${JSON.stringify(path.join(piAiDir, "dist/models.js"))};
        export { isContextOverflow } from ${JSON.stringify(path.join(piAiDir, "dist/utils/overflow.js"))};
        export { getCurrentSystemMessage } from ${JSON.stringify(path.join(piAiDir, "dist/utils/transcript.js"))};
        export { uuidv7 } from ${JSON.stringify(path.join(piAiDir, "dist/utils/uuid.js"))};
        export { PI_AI_VERSION } from ${JSON.stringify(path.join(piAiDir, "dist/utils/version.js"))};
        export default {};
      `,
      loader: "js",
    }));

    build.onLoad({ filter: /.*/, namespace: "oar-optional-stub" }, (args) => {
      const msg = JSON.stringify(`Optional dependency ${args.path} is not bundled in dex-oar`);
      return {
        contents: `
          const fail = () => { throw new Error(${msg}); };
          export const registerBunOAuthFlows = fail;
          export const registerLazyBedrockProvider = fail;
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
  define: { __OAR_VERSION__: JSON.stringify(oarVersion) },
  plugins: [optionalStubPlugin],
  outdir: path.dirname(outFile),
  naming: path.basename(outFile),
});

if (!result.success) {
  for (const log of result.logs) {
    console.error(log);
  }
  process.exit(1);
}
const sizes = result.outputs.map((o) => `${(o.size / 1024).toFixed(1)} KB`).join(", ");
const gzFile = `${outFile}.gz`;
const gz = gzipSync(readFileSync(outFile), { level: 9 });
writeFileSync(gzFile, gz);
console.log(`Built ${outFile} (${sizes}) and ${gzFile} (${(gz.length / 1024).toFixed(1)} KB)`);

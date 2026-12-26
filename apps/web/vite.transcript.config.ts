import { createHash } from "node:crypto";
import { readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { defineConfig, type Plugin, type PluginOption } from "vite-plus";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { fileURLToPath, URL } from "node:url";
import { hoistShadowDomCss } from "./src/lib/shadow-dom-css";

const docCssPlaceholder = "__DEX_TRANSCRIPT_DOC_CSS__";

type ManifestEntry = {
  file: string;
  src?: string;
  css?: string[];
};

function shadowDomCompatPlugin(): Plugin {
  let scopedCssFileName = "";
  let docCssFileName = "";

  return {
    name: "dex-shadow-dom-compat",
    enforce: "post",
    generateBundle(_options, bundle) {
      scopedCssFileName = "";
      docCssFileName = "";

      for (const [fileName, asset] of Object.entries(bundle)) {
        if (asset.type !== "asset" || !fileName.endsWith(".css")) continue;

        const raw =
          asset.source instanceof Uint8Array ? new TextDecoder().decode(asset.source) : String(asset.source);

        const { scopedCss, docCss } = hoistShadowDomCss(raw);

        asset.source = scopedCss;

        if (!scopedCssFileName) scopedCssFileName = fileName;

        if (!docCssFileName) {
          const hash = createHash("sha256").update(docCss).digest("base64url").slice(0, 8);
          docCssFileName = `assets/transcript-document-${hash}.css`;
          this.emitFile({
            type: "asset",
            fileName: docCssFileName,
            source: docCss,
          });
        }
      }

      if (!docCssFileName) return;

      for (const item of Object.values(bundle)) {
        if (item.type === "chunk" && item.code.includes(docCssPlaceholder)) {
          item.code = item.code.replaceAll(docCssPlaceholder, docCssFileName);
        }
      }
    },
    async writeBundle(options) {
      if (!options.dir || !docCssFileName) return;

      const manifestPath = join(options.dir, "manifest.json");
      const raw = await readFile(manifestPath, "utf8");
      // SAFETY: Vite writes manifest.json as a JSON object mapping source keys to ManifestEntry objects.
      const parsed = JSON.parse(raw) as Record<string, ManifestEntry>;
      const entry = parsed["transcript-embed.html"];

      if (entry && scopedCssFileName && !(entry.css ?? []).includes(scopedCssFileName)) {
        entry.css = [...(entry.css ?? []), scopedCssFileName];
      }

      parsed["transcript-document.css"] = {
        file: docCssFileName,
        src: "transcript-document.css",
      };

      await writeFile(manifestPath, `${JSON.stringify(parsed, null, 2)}\n`, "utf8");

      // Link the hoisted @font-face/@property sheet explicitly in standalone HTML mode
      // (used by native macOS/iOS/Android WebViews) as well as Shadow DOM mode.
      const htmlPath = join(options.dir, "transcript-embed.html");
      const html = await readFile(htmlPath, "utf8");
      const docHref = `/transcript/${docCssFileName}`;

      if (!html.includes(docHref) && html.includes("</head>")) {
        const tag = `    <link rel="stylesheet" crossorigin href="${docHref}">\n  </head>`;
        await writeFile(htmlPath, html.replace("  </head>", tag), "utf8");
      }
    },
  };
}

export default defineConfig({
  base: "/transcript/",
  publicDir: false,
  // SAFETY: react and tailwindcss each return a plugin array, which the config flattens.
  plugins: [react(), tailwindcss(), shadowDomCompatPlugin()] as PluginOption[],
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
    },
  },
  build: {
    outDir: fileURLToPath(new URL("./dist-transcript", import.meta.url)),
    emptyOutDir: true,
    cssCodeSplit: false,
    manifest: "manifest.json",
    rollupOptions: {
      input: fileURLToPath(new URL("./transcript-embed.html", import.meta.url)),
      output: {
        entryFileNames: "assets/transcript-embed-[hash].js",
        chunkFileNames: "assets/[name]-[hash].js",
        assetFileNames: (asset) => {
          const names = asset.names ?? (asset.name ? [asset.name] : []);

          if (names.some((name) => name.endsWith(".css"))) return "assets/transcript-embed-[hash].css";

          return "assets/[name]-[hash][extname]";
        },
      },
    },
  },
});

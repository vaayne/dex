import { defineConfig, type Plugin, type PluginOption } from "vite-plus";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { fileURLToPath, URL } from "node:url";

// Rewrite `:root` selectors inside the embed CSS so CSS custom properties resolve
// on both standalone `<html>` and Shadow DOM `:host`, and emit a companion
// document-level sheet with `@font-face` and `@property` rules that browsers
// ignore when placed solely inside a ShadowRoot.
function shadowDomCompatPlugin(): Plugin {
  const hoistRules = (css: string) => {
    const docBlocks: string[] = [];

    const extractAtRule = (source: string, ruleName: string): string => {
      let result = "";
      let index = 0;

      while (index < source.length) {
        const start = source.indexOf(ruleName, index);

        if (start === -1) {
          result += source.slice(index);
          break;
        }

        const before = start > 0 ? source[start - 1] : "";

        if (before !== "" && /[a-zA-Z0-9_-]/.test(before)) {
          result += source.slice(index, start + ruleName.length);
          index = start + ruleName.length;
          continue;
        }

        const braceStart = source.indexOf("{", start);

        if (braceStart === -1) {
          result += source.slice(index);
          break;
        }

        let depth = 0;
        let end = braceStart;

        while (end < source.length) {
          if (source[end] === "{") depth += 1;
          else if (source[end] === "}") {
            depth -= 1;

            if (depth === 0) {
              end += 1;
              break;
            }
          }

          end += 1;
        }

        result += source.slice(index, start);
        docBlocks.push(source.slice(start, end));
        index = end;
      }

      return result;
    };

    const withoutFonts = extractAtRule(css, "@font-face");
    const withoutProperties = extractAtRule(withoutFonts, "@property");
    const scopedCss = withoutProperties.replaceAll(":root", ":host, :root");

    return {
      scopedCss: `${docBlocks.join("\n")}\n${scopedCss}`,
      docCss: docBlocks.join("\n"),
    };
  };

  return {
    name: "dex-shadow-dom-compat",
    enforce: "post",
    generateBundle(_options, bundle) {
      for (const [fileName, asset] of Object.entries(bundle)) {
        if (asset.type !== "asset" || !fileName.endsWith(".css")) continue;

        const raw =
          asset.source instanceof Uint8Array ? new TextDecoder().decode(asset.source) : String(asset.source);

        const { scopedCss, docCss } = hoistRules(raw);

        asset.source = scopedCss;
        this.emitFile({
          type: "asset",
          fileName: "transcript-document.css",
          source: docCss,
        });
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
    outDir: fileURLToPath(new URL("../../experiments/nsgo-hybrid/public/transcript", import.meta.url)),
    emptyOutDir: true,
    cssCodeSplit: false,
    rollupOptions: {
      input: fileURLToPath(new URL("./transcript-embed.html", import.meta.url)),
      output: {
        entryFileNames: "transcript-embed.js",
        chunkFileNames: "assets/[name]-[hash].js",
        assetFileNames: (asset) => {
          const names = asset.names ?? (asset.name ? [asset.name] : []);

          if (names.some((name) => name.endsWith(".css"))) return "transcript-embed.css";

          return "assets/[name]-[hash][extname]";
        },
      },
    },
  },
});

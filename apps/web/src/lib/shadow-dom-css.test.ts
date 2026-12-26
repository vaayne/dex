import { expect, test } from "vite-plus/test";
import { hoistShadowDomCss } from "./shadow-dom-css";

test("hoistShadowDomCss extracts @font-face and @property and rewrites :root selectors safely", () => {
  const input = [
    `@font-face { font-family: "Geist Variable"; src: url("./geist.woff2") format("woff2"); }`,
    `@property --tw-translate-x { syntax: "*"; inherits: false; initial-value: 0; }`,
    `:root { --dex-chat-prose-max: 680px; }`,
    `:root[data-chat-width="wide"] { --dex-chat-prose-max: 1280px; }`,
    `:root[data-chat-width="wide"] .dex-markdown { line-height: 1.68; }`,
    `:root[data-chat-width="wide"] .dex-markdown.dex-prose-cjk { line-height: 1.8; }`,
    `.dark { color-scheme: dark; }`,
  ].join("\n");

  const { scopedCss, docCss } = hoistShadowDomCss(input);

  expect(docCss).toContain(`@font-face { font-family: "Geist Variable"`);
  expect(docCss).toContain(`@property --tw-translate-x`);
  expect(docCss).not.toContain("--dex-chat-prose-max");

  expect(scopedCss).toContain(":host, :root { --dex-chat-prose-max: 680px; }");
  expect(scopedCss).toContain(
    ':is(:root[data-chat-width="wide"], .dex-transcript-root[data-chat-width="wide"]) { --dex-chat-prose-max: 1280px; }',
  );
  expect(scopedCss).toContain(
    ':is(:root[data-chat-width="wide"], .dex-transcript-root[data-chat-width="wide"]) .dex-markdown { line-height: 1.68; }',
  );
  // Regression guard: `:root[data-chat-width="wide"]` must never turn into bare `:host, :root[data-chat-width="wide"]`.
  expect(scopedCss).not.toContain(':host, :root[data-chat-width="wide"]');
});

test("hoistShadowDomCss preserves braces inside quoted strings in @font-face", () => {
  const input = `@font-face { font-family: "Weird {Font}"; src: local("Arial"); }\n:root { --a: 1; }`;
  const { scopedCss, docCss } = hoistShadowDomCss(input);

  expect(docCss).toBe(`@font-face { font-family: "Weird {Font}"; src: local("Arial"); }`);
  expect(scopedCss).toContain(":host, :root { --a: 1; }");
});

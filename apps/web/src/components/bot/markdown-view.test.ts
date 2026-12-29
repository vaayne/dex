import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { renderMermaid } from "../../lib/mermaid";
import { MarkdownBody } from "../markdown-body";
import { Markdown } from "./markdown-view";
import { MermaidBlock } from "./mermaid-view";

const multiColumnTable = [
  "| Surface | Mode | Notes |",
  "| --- | --- | --- |",
  "| Desktop | Centered | Keeps comfortable reading width with wide tables scrolling cleanly. |",
  "| Pad | Compact | Short column labels must never break letter by letter. |",
].join("\n");

test("chat Markdown tables reset overflow-wrap and prevent header collapse", () => {
  const html = renderToStaticMarkup(createElement(Markdown, { text: multiColumnTable }));

  expect(html).toContain("overflow-x-auto");
  expect(html).toContain('<table class="w-full text-left text-sm break-normal [overflow-wrap:normal]">');
  expect(html).toContain("whitespace-nowrap");
  expect(html).toContain("Desktop");
  expect(html).toContain("Pad");
});

test("MarkdownBody tables apply the same overflow-wrap and nowrap header protection", () => {
  const html = renderToStaticMarkup(createElement(MarkdownBody, { content: multiColumnTable }));

  expect(html).toContain("overflow-x-auto");
  expect(html).toContain('<table class="w-full text-left text-sm break-normal [overflow-wrap:normal]">');
  expect(html).toContain("whitespace-nowrap");
  expect(html).toContain("Desktop");
});

test("mermaid fenced blocks stay source code during streaming and match case-insensitively", () => {
  const source = "flowchart LR\n  A[Start] --> B[End]";

  const streamingHtml = renderToStaticMarkup(
    createElement(Markdown, {
      text: `\`\`\`mermaid\n${source}\n\`\`\``,
      streaming: true,
    }),
  );

  expect(streamingHtml).toContain('data-mermaid-state="streaming"');
  expect(streamingHtml).toContain("A[Start] --&gt; B[End]");
  expect(streamingHtml).not.toContain('aria-label="Mermaid view"');
  expect(streamingHtml).toContain(">Copy<");

  const upperHtml = renderToStaticMarkup(
    createElement(Markdown, {
      text: `\`\`\`Mermaid\n${source}\n\`\`\``,
      streaming: false,
    }),
  );

  expect(upperHtml).toContain('data-mermaid-state="rendering"');
});

test("MermaidBlock renders SVG with Diagram/Code toggle and silent fallback on syntax errors", () => {
  const source = "graph TD\n  A --> B";
  const svg = '<svg viewBox="0 0 100 40"><text>Diagram</text></svg>';

  const diagramHtml = renderToStaticMarkup(
    createElement(MermaidBlock, {
      text: source,
      initialOutcome: { status: "ready", text: source, svg },
      initialView: "diagram",
    }),
  );

  expect(diagramHtml).toContain('data-mermaid-state="diagram"');
  expect(diagramHtml).toContain('aria-label="Mermaid view"');
  expect(diagramHtml).toContain(">Diagram<");
  expect(diagramHtml).toContain(">Code<");
  expect(diagramHtml).toContain(">Copy<");
  expect(diagramHtml).toContain("dex-mermaid overflow-x-auto");
  expect(diagramHtml).toContain("<svg");

  const codeViewHtml = renderToStaticMarkup(
    createElement(MermaidBlock, {
      text: source,
      initialOutcome: { status: "ready", text: source, svg },
      initialView: "code",
    }),
  );

  expect(codeViewHtml).toContain('data-mermaid-state="code"');
  expect(codeViewHtml).toContain(">Wrap<");
  expect(codeViewHtml).toContain("A --&gt; B");
  expect(codeViewHtml).not.toContain("<svg viewBox");

  const errorHtml = renderToStaticMarkup(
    createElement(MermaidBlock, {
      text: "not valid mermaid %%%%",
      initialOutcome: { status: "error", text: "not valid mermaid %%%%" },
    }),
  );

  expect(errorHtml).toContain('data-mermaid-state="error"');
  expect(errorHtml).toContain("Could not render diagram");
  expect(errorHtml).toContain("not valid mermaid %%%%");
  expect(errorHtml).not.toContain('role="alert"');
  expect(errorHtml).not.toContain('aria-label="Mermaid view"');
});

test("fenced code blocks use a single tinted frame and compact 28px header bar", () => {
  const html = renderToStaticMarkup(createElement(Markdown, { text: "```ts\nconst gap = 12;\n```" }));

  expect(html).toContain("dex-content-frame");
  expect(html).toContain("dex-content-frame-bar flex h-7");
  expect(html).toContain("dex-frame-action");
  expect(html).toContain("dex-code-pre overflow-x-auto bg-transparent");
  expect(html).not.toContain("min-h-11");
});

test("markdown h4, calibrated inline code, and streaming wrap flag", () => {
  const sample = "#### Handoff checklist\n\nSet `display: grid` on the wrapper.";
  const html = renderToStaticMarkup(createElement(Markdown, { text: sample }));

  expect(html).toContain(
    '<h4 class="mt-5 mb-1 font-sans text-dex-prose leading-snug font-semibold tracking-[-0.01em] text-foreground">',
  );
  expect(html).toContain('<code class="dex-inline-code inline rounded-md bg-muted px-1.5 py-0.5 font-mono">');
  expect(html).not.toContain('font-mono text-sm">display: grid');
  expect(html).not.toContain('data-streaming="true"');

  const streamingHtml = renderToStaticMarkup(createElement(Markdown, { text: sample, streaming: true }));
  expect(streamingHtml).toContain('data-streaming="true"');
});

test("renderMermaid safely returns ok=false without throwing on blank input or missing DOM", async () => {
  expect(await renderMermaid("   ", false)).toEqual({ ok: false });
  expect(await renderMermaid("graph TD\n  A --> B", true)).toEqual({ ok: false });
});

test("user markup stays literal beside code, links and private-use characters", () => {
  const text = [
    '<div><a href="https://fake.org">example</a></div>',
    "**first**\n**second**",
    "inline <strong>literal</strong> **限制：**这篇 &#57344; \uE001",
    "<https://example.org> <me@example.org> [x](<https://a.com/b c>) [path](/\uE000/%EE%80%81)",
    "`<i>&lt;`",
    "```unknown\n<a>&lt; &#57344; \uE000\n```",
  ].join("\n\n");

  const html = renderToStaticMarkup(createElement(Markdown, { text, user: true }));

  expect(html).toContain(
    "&lt;div&gt;&lt;a href=&quot;https://fake.org&quot;&gt;example&lt;/a&gt;&lt;/div&gt;",
  );
  expect(html).toMatch(/first<\/strong>\n<strong[^>]*>second/);
  expect(html).toContain("&lt;strong&gt;literal&lt;/strong&gt;");
  expect(html).toContain(">限制：</strong>这篇 \uE000 \uE001");
  expect(html).toContain('href="https://example.org"');
  expect(html).toContain('href="mailto:me@example.org"');
  expect(html).toContain('href="https://a.com/b%20c"');
  expect(html).toContain('href="/%EE%80%80/%EE%80%81"');
  expect(html).toContain("&lt;i&gt;&amp;lt;</code>");
  expect(html).toContain("<code>&lt;a&gt;&amp;lt; &amp;#57344; \uE000</code>");
});

test("chat and Task render GFM and filter decoded URLs before creating links and images", () => {
  const text = [
    "<div>hidden</div>",
    "- [x] ~~done~~\n- [ ] https://example.org",
    "[bad](javascript&colon;alert) ![bad](data&#58;text/plain,test) [bad](java&#x73;cript:alert)",
    "[local](/tasks/1?q=a:b) [mail](mailto:a@example.org) [remote](//example.org)",
  ].join("\n\n");

  const chat = renderToStaticMarkup(createElement(Markdown, { text }));
  const task = renderToStaticMarkup(createElement(MarkdownBody, { content: text }));

  for (const html of [chat, task]) {
    expect(html).not.toMatch(/hidden|javascript:|<img|data:text/);
    expect(html).toContain("<del>done</del>");
    expect(html).toMatch(/<input[^>]*disabled=""[^>]*checked=""/);
    expect(html).toContain('href="https://example.org"');
  }

  expect(chat).toContain('href="/tasks/1?q=a:b"');
  expect(chat).toContain('href="mailto:a@example.org"');
  expect(task.match(/href=/g)).toHaveLength(1);
});

test.each(["> ```\n> code", "- ```\n  code"])(
  "user HTML stays literal after a container ends an open fence in %s",
  (start) => {
    const text = start + "\n\n<div>![pic](/x)</div>";
    const html = renderToStaticMarkup(createElement(Markdown, { text, user: true }));

    expect(html).not.toContain("<img");
    expect(html).toContain("&lt;div&gt;![pic](/x)&lt;/div&gt;");
    expect(html).toMatch(/<code>code\n?<\/code>/);
  },
);

test.each([
  ['> ~~~html\n> <img\n> src="a">\n> ~~~', /<code[^>]*>&lt;img\nsrc=&quot;a&quot;&gt;<\/code>/],
  ["- item\n  ~~~\n  text\n\n<div>![pic](/x)</div>", /&lt;div&gt;!\[pic\]\(\/x\)&lt;\/div&gt;/],
  ["> <div>\n>![pic](/x)\n> </div>", /&lt;div&gt;\n!\[pic\]\(\/x\)\n&lt;\/div&gt;/],
  ["- item\n\n  <div>hello</div>\n~~~js\nconst a=1\n~~~", /<code[^>]*>const a=1<\/code>/],
  ["- item\n\n  <div>hello</div>\n**outside**", />outside<\/strong>/],
  ["<p>hey</p>\n\n**outside**", /&lt;p&gt;hey&lt;\/p&gt;[\s\S]*>outside<\/strong>/],
  ["> - item\n>\n>   <div>![pic](/x)</div>\n\n**after**", />after<\/strong>/],
])("user HTML follows Markdown container boundaries in %s", (text, expected) => {
  const html = renderToStaticMarkup(createElement(Markdown, { text, user: true }));

  expect(html).not.toContain("<img");
  expect(html.replace(/<\/?span[^>]*>/g, "")).toMatch(expected);
});

test.each([
  ["hello", "hello"],
  ["<strong>ok</strong>", "**ok**"],
  ['<a href="https://example.org">ok</a>', "[ok](https://example.org)"],
])("literal and generated paragraphs keep their source order for %s", (body, markdown) => {
  const literal = "<p>" + body + "</p>";

  for (const first of [true, false]) {
    const text = (first ? [literal, markdown] : [markdown, literal]).join("\n\n");
    const html = renderToStaticMarkup(createElement(Markdown, { text, user: true }));

    expect(html).toContain("&lt;p&gt;");
    expect(html.match(/<p\b/g)).toHaveLength(2);
    expect(html.indexOf("&lt;p&gt;") < html.indexOf("</p>")).toBe(first);
    expect(html.match(/<a\b/g) ?? []).toHaveLength(body.includes("<a ") ? 1 : 0);
    expect(html.match(/<strong\b/g) ?? []).toHaveLength(body.includes("<strong>") ? 1 : 0);
  }
});

test("inline user HTML stays literal without swallowing formatting, links or copied code", () => {
  const text = [
    "a <script>foo</script> b **bold**",
    "~~~js\nx\n~~~",
    'a <iframe src="/x"></iframe> b [ok](/x)',
  ].join("\n\n");

  const html = renderToStaticMarkup(createElement(Markdown, { text, user: true }));

  expect(html).not.toMatch(/<script|<iframe/);
  expect(html).toContain("&lt;script&gt;foo&lt;/script&gt;");
  expect(html).toContain(">bold</strong>");
  expect(html).toContain(">Copy</button>");
  expect(html.replace(/<\/?span[^>]*>/g, "")).toMatch(/<code[^>]*>x<\/code>/);
  expect(html).toContain("&lt;iframe src=&quot;/x&quot;&gt;&lt;/iframe&gt;");
  expect(html.match(/href="\/x"/g)).toHaveLength(1);
});

test("user HTML blocks preserve literal tags and entity spelling", () => {
  const text = "<script>foo</script>\n\n<div>&lt;script>foo&lt;/script></div>";
  const html = renderToStaticMarkup(createElement(Markdown, { text, user: true }));

  expect(html).not.toContain("<script");
  expect(html).toContain("&lt;script&gt;foo&lt;/script&gt;");
  expect(html).toContain("&lt;div&gt;&amp;lt;script&gt;foo&amp;lt;/script&gt;&lt;/div&gt;");
});

test("user HTML blocks and multiline tags cannot turn literal content into images or links", () => {
  const text = [
    "<div>![pic](/x)</div>",
    "<div>\nhttps://example.org\n</div>",
    '<img\nsrc="https://example.org/x">',
    'inline <img\nalt="a > b" src="https://example.org/image"> **after**',
    "<https://example.org/ok>\n<div>![inline](/inline)</div>",
    "> <div>![quote](/quote)</div>\n**outside**",
    "- <div>![list](/list)</div>",
    "paragraph\n<span>\n**still inline**\n</span>",
    "<script>\n\n![body](/body)\n</script>",
    "<pre>![raw](/raw)</pre>\n**next**",
    "```txt\n<div>![pic](/x)</div>\n```",
  ].join("\n\n");

  const html = renderToStaticMarkup(createElement(Markdown, { text, user: true }));

  expect(html).not.toContain("<img");
  expect(html.match(/href=/g)).toHaveLength(1);
  expect(html).toContain('href="https://example.org/ok"');
  expect(html).toContain("&lt;div&gt;![pic](/x)&lt;/div&gt;");
  expect(html).toContain("&lt;div&gt;\nhttps://example.org\n&lt;/div&gt;");
  expect(html).toContain("&lt;img\nsrc=&quot;https://example.org/x&quot;&gt;");
  expect(html).toContain(">after</strong>");
  expect(html).toContain(">next</strong>");
  expect(html).toContain(">outside</strong>");
  expect(html).toContain(">still inline</strong>");
  expect(html).toContain("<code>&lt;div&gt;![pic](/x)&lt;/div&gt;</code>");
});

test("footnotes and repeated references link only to generated targets in the same chat message", () => {
  const text = 'a[^1] b[^1]\n\n[^1]: note\n\n<li id="fn-99">raw</li>';

  const html = renderToStaticMarkup(
    createElement(
      "main",
      null,
      createElement(Markdown, { text }),
      createElement(Markdown, { text, user: true }),
    ),
  );

  const ids = [...html.matchAll(/ id="([^"]+)"/g)].map((match) => match[1]);
  const links = [...html.matchAll(/ href="#([^"]+)"/g)].map((match) => match[1]);

  expect(new Set(ids).size).toBe(6);
  expect(links).toHaveLength(8);
  expect(new Set(links)).toEqual(new Set(ids));
  expect(ids.join(" ")).not.toContain("fn-99");
  expect(renderToStaticMarkup(createElement(MarkdownBody, { content: text }))).not.toMatch(/ (?:href|id)=/);
});

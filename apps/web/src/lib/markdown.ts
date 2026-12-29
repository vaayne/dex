import { renderToHtml } from "@pierre/words/no-math";
import { createElement, type FunctionComponent, type ReactNode } from "react";

type Props = {
  children?: ReactNode;
  href?: string;
  src?: string;
  alt?: string;
  title?: string;
  language?: string;
  text?: string;
};

export type Components = Partial<Record<string, FunctionComponent<Props>>>;

const decoder = new TextDecoder();

const tags = new Set(
  "p h1 h2 h3 h4 h5 h6 blockquote ul ol li em strong del a img code pre br hr input table thead tbody tr th td sup section".split(
    " ",
  ),
);

const entities = new Map([
  ["&amp;", "&"],
  ["&lt;", "<"],
  ["&gt;", ">"],
  ["&quot;", '"'],
]);

// Reserve markers that cannot also come from character references or encoded URLs.
function protectTags(text: string) {
  const used = new Set(text);

  for (const [, decimal, hex] of text.matchAll(/&#(?:(\d+)|[xX]([\da-fA-F]+));/g)) {
    used.add(String.fromCharCode(decimal ? Number(decimal) : Number.parseInt(hex, 16)));
  }

  for (const [encoded] of text.matchAll(/%ee%[89ab][\da-f]%[89ab][\da-f]/gi)) {
    used.add(decodeURIComponent(encoded));
  }

  // Keep angle destinations and autolinks. Hide attributes too, so a URL in a
  // literal <a> or <img> cannot turn into a Markdown link.
  const angle =
    /\]\(\s*<|\]:\s*<|<[a-z][a-z\d+.-]{1,31}:[^<>\s]*>|<[^<>\s@]+@[^<>\s@]+>|<[a-z][\w-]*[ \t][^<>\n]*>|<(?=[a-z!/?])/gi;

  const literals = new Map<string, string>();
  let next = 0xe000;

  const source = text.replace(angle, (part) => {
    if (part !== "<" && !/^<[a-z][\w-]*[ \t]/i.test(part)) return part;

    while (next <= 0xefff && used.has(String.fromCharCode(next))) next++;

    if (next > 0xefff) return part;
    const mark = String.fromCharCode(next++);
    literals.set(mark, part);

    return mark;
  });

  if (next > 0xefff) return;

  return {
    source,
    restore: (value: string) => value.replace(/[\uE000-\uEFFF]/g, (char) => literals.get(char) ?? char),
    restoreUrl: (value: string) =>
      value.replace(/%EE%[89AB][\dA-F]%[89AB][\dA-F]/g, (encoded) => {
        const part = literals.get(decodeURIComponent(encoded));

        return part ? encodeURIComponent(part) : encoded;
      }),
  };
}

function safeUrl(url: string | undefined) {
  if (!url || (/^[^/?#]*:/.test(url) && !/^(?:https?|ircs?|mailto|xmpp):/i.test(url))) return;

  return url;
}

type Frame = {
  tag: string;
  attrs: Map<string, string>;
  children: ReactNode[];
  language?: string;
};

// Read only Words' fixed output vocabulary. Never parse with a browser, forward attributes,
// or retry unexpected markup as HTML. The same reader runs in SSR and the browser.
export function renderMarkdown(text: string, components: Components, user = false) {
  const protect = user && text.includes("<");
  const tagsInText = protect ? protectTags(text) : undefined;

  if (protect && !tagsInText) return text;
  const html = decoder.decode(renderToHtml(tagsInText?.source ?? text, { skipHtml: true, cjk: true }));

  const decode = (value: string) => {
    const data = value.replace(/&(?:amp|lt|gt|quot);/g, (entity) => entities.get(entity)!);

    return tagsInText ? tagsInText.restore(data) : data;
  };

  const url = (value?: string) => safeUrl(value && tagsInText ? tagsInText.restoreUrl(value) : value);

  const stack: Frame[] = [];
  let frame: Frame = { tag: "", attrs: new Map(), children: [] };
  const token = /([^<]+)|<(\/?)([a-z1-6]+)/y;
  const attr = / ([a-z-]+)(?:="([^"]*)")?/y;
  const end = / ?\/?>/y;

  while (token.lastIndex < html.length) {
    const match = token.exec(html);

    if (!match) return text;
    const [, data, closing, tag] = match;

    if (data) {
      if (data !== "\n" || !/^(?:table|thead|tbody|tr|ul|ol|blockquote|section|)$/.test(frame.tag))
        frame.children.push(decode(data));
      continue;
    }

    if (!tags.has(tag)) return text;

    if (!closing) {
      const attrs = new Map<string, string>();
      attr.lastIndex = token.lastIndex;

      for (let field = attr.exec(html); field; field = attr.exec(html)) {
        const [, key, value = ""] = field;

        if (
          !/^(?:href|src|alt|title|class|type|checked|disabled|align|start|id|data-footnotes?|data-footnote-(?:ref|backref|backref-idx)|aria-label)$/.test(
            key,
          )
        )
          return text;
        attrs.set(key, decode(value));
        token.lastIndex = attr.lastIndex;
      }

      stack.push(frame);
      frame = { tag, attrs, children: [] };
    } else if (frame.tag !== tag) return text;

    end.lastIndex = token.lastIndex;

    if (!end.test(html)) return text;
    token.lastIndex = end.lastIndex;

    if (!closing && !/^(?:br|hr|img|input)$/.test(tag)) continue;

    const { attrs, children, language } = frame;
    const parent = stack.pop();

    if (!parent) return text;
    frame = parent;
    const key = frame.children.length;
    const component = components[tag] ?? tag;
    let node: ReactNode;

    if (tag === "img") {
      const src = url(attrs.get("src"));
      const alt = attrs.get("alt");
      node = src ? createElement(component, { key, src, alt, title: attrs.get("title") }) : alt;
    } else if (tag === "input") {
      node = createElement("input", { key, type: "checkbox", disabled: true, checked: attrs.has("checked") });
    } else if (tag === "br" || tag === "hr") {
      node = createElement(tag, { key });
    } else if (tag === "code" && frame.tag === "pre") {
      frame.language = attrs.get("class")?.replace(/^language-/, "");
      frame.children.push(children.join(""));
      continue;
    } else if (tag === "pre") {
      const code = children.join("");
      node = createElement(
        component,
        { key, language, text: code.replace(/\n$/, "") },
        createElement(components.code ?? "code", { language }, code),
      );
    } else if (tag === "a") {
      node = createElement(component, { key, href: url(attrs.get("href")) }, children);
    } else {
      node = createElement(component, { key }, children);
    }

    frame.children.push(node);
  }

  return stack.length ? text : frame.children;
}

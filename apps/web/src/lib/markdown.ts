import { renderToHtml } from "@pierre/words/no-math";
import { createElement, type FunctionComponent, type ReactNode } from "react";

type Props = {
  children?: ReactNode;
  href?: string;
  id?: string;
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

function decode(value: string) {
  return value.replace(/&(?:amp|lt|gt|quot);/g, (entity) => entities.get(entity)!);
}

// Words omits raw HTML from the trusted stream. Walk its output with the
// unfiltered rendering in parallel. Only the trusted stream supplies tags,
// attributes and code. Gaps in the other stream are React text children.
function literalReader(source: string, html: string, raw: string) {
  // A literal <p> and a generated paragraph can be byte-for-byte identical.
  // Change case only in a probe. Words preserves source tag spelling but
  // always emits lowercase Markdown tags. Keep code and attributes verbatim.
  const marked = source.replace(/<\/?([a-z][a-z0-9]*)(?=[\s/>])/g, (tag, name) =>
    tags.has(name) ? tag.toUpperCase() : tag,
  );

  const probe = marked === source ? raw : decoder.decode(renderToHtml(marked, { cjk: true }));

  if (probe.length !== raw.length || probe.toLowerCase() !== raw.toLowerCase()) return;

  const positions = raw.replace(/<\/?[a-z]/g, (prefix, at) =>
    probe.startsWith(prefix.toUpperCase(), at) ? prefix.toUpperCase() : prefix,
  );

  let offset = 0;
  const inline = /<!--[^]*?-->|<(?:[^<>"']|"[^"]*"|'[^']*')*>/y;

  return {
    before(start: number, end: number) {
      const extra = raw.length - offset - (html.length - start);
      const at = positions.indexOf(html.slice(start, end), offset);

      if (at < 0 || at > offset + extra) return;
      const literal = raw.slice(offset, at);
      offset = at + end - start;

      return literal;
    },
    text(data: string) {
      let result = "";
      let start = 0;

      for (let i = 0; i < data.length; i++) {
        while (raw[offset] === "<") {
          inline.lastIndex = offset;
          const match = inline.exec(raw);

          if (!match) return;
          result += decode(data.slice(start, i)) + match[0];
          start = i;
          offset = inline.lastIndex;
        }

        if (raw[offset] !== data[i]) return;
        offset++;
      }

      return result + decode(data.slice(start));
    },
    rest: () => raw.slice(offset),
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
export function renderMarkdown(text: string, components: Components, user = false, scope?: string) {
  const html = decoder.decode(renderToHtml(text, { skipHtml: true, cjk: true }));
  const raw = user && text.includes("<") ? decoder.decode(renderToHtml(text, { cjk: true })) : html;
  const literals = raw === html ? undefined : literalReader(text, html, raw);

  if (raw !== html && !literals) return text;
  const stack: Frame[] = [];
  let frame: Frame = { tag: "", attrs: new Map(), children: [] };
  const token = /([^<]+)|<(\/?)([a-z1-6]+)/y;
  const attr = / ([a-z-]+)(?:="([^"]*)")?/y;
  const end = / ?\/?>/y;

  while (token.lastIndex < html.length) {
    const start = token.lastIndex;
    const match = token.exec(html);

    if (!match) return text;
    const [, data, closing, tag] = match;

    if (data) {
      const value = literals ? literals.text(data) : decode(data);

      if (value === undefined) return text;

      if (value !== "\n" || !/^(?:table|thead|tbody|tr|ul|ol|blockquote|section|)$/.test(frame.tag))
        frame.children.push(value);
      continue;
    }

    if (!tags.has(tag)) return text;

    const container = frame;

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

    if (literals) {
      const literal = literals.before(start, token.lastIndex);

      if (literal === undefined) return text;

      if (literal) container.children.push(literal);
    }

    if (!closing && !/^(?:br|hr|img|input)$/.test(tag)) continue;

    const { attrs, children, language } = frame;
    const parent = stack.pop();

    if (!parent) return text;
    frame = parent;
    const key = frame.children.length;
    const component = components[tag] ?? tag;
    let node: ReactNode;

    if (tag === "img") {
      const src = safeUrl(attrs.get("src"));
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
      const href = safeUrl(attrs.get("href"));
      const ref = attrs.has("data-footnote-ref");
      const back = attrs.has("data-footnote-backref");
      const id = attrs.get("id");

      node = createElement(
        component,
        {
          key,
          id: scope && ref && id && /^fnref-\d+(?:-\d+)?$/.test(id) ? scope + id : undefined,
          href:
            scope && (ref || back) && href && /^#fn(?:ref)?-\d+(?:-\d+)?$/.test(href)
              ? "#" + scope + href.slice(1)
              : href,
        },
        children,
      );
    } else if (tag === "li" && scope && frame.tag === "ol" && stack.at(-1)?.attrs.has("data-footnotes")) {
      const id = attrs.get("id");
      node = createElement(
        component,
        { key, id: id && /^fn-\d+$/.test(id) ? scope + id : undefined },
        children,
      );
    } else {
      node = createElement(component, { key }, children);
    }

    frame.children.push(node);
  }

  const rest = literals?.rest();

  if (rest) frame.children.push(rest);

  return stack.length ? text : frame.children;
}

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
  const html = decoder.decode(renderToHtml(text, { cjk: true, escapeHtml: user, skipHtml: !user }));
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

  return stack.length ? text : frame.children;
}

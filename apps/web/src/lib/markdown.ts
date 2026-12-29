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

// Reserve markers that cannot also come from character references or encoded URLs.
function protectTags(text: string) {
  const used = new Set(text);

  for (const [, decimal, hex] of text.matchAll(/&#(?:(\d+)|[xX]([\da-fA-F]+));/g)) {
    used.add(String.fromCharCode(decimal ? Number(decimal) : Number.parseInt(hex, 16)));
  }

  for (const [encoded] of text.matchAll(/%ee%[89ab][\da-f]%[89ab][\da-f]/gi)) {
    used.add(decodeURIComponent(encoded));
  }

  const literals = new Map<string, string>();
  let next = 0xe000;

  function hide(part: string) {
    while (next <= 0xefff && used.has(String.fromCharCode(next))) next++;

    if (next > 0xefff) return part;
    const mark = String.fromCharCode(next++);
    literals.set(mark, part);

    return mark;
  }

  // Ask Words which lines open HTML blocks. Within a block even Markdown
  // image syntax is literal. Keep quote prefixes and code fences structural.
  let previous = "";
  let block: { end: RegExp; prefix: string; code: boolean } | undefined;

  const blocks = text.replace(/^.*$/gm, (line) => {
    const above = previous;
    previous = "";

    // A fence ends with its enclosing quote or list item. Blank lines can
    // continue a list item without its indentation.
    if (block && !line.startsWith(block.prefix)) {
      if (block.code && !line.trim() && !block.prefix.includes(">")) return line;
      block = undefined;
    }

    const prefix = block?.prefix ?? /^(?: {0,3}(?:>[ \t]?|(?:[-+*]|\d{1,9}[.)])[ \t]+))*/.exec(line)![0];
    const body = line.slice(prefix.length);

    if (block?.code) {
      if (block.end.test(body)) block = undefined;

      return line;
    }

    if (!block) {
      // A list marker is replaced by indentation on subsequent lines.
      const continuation = prefix.replace(/[^>\s]/g, " ");
      const fence = /^ {0,3}(~{3,}|`{3,}(?=[^`]*$))/.exec(body)?.[1];

      if (fence) {
        const end = new RegExp("^ {0,3}" + fence[0] + "{" + fence.length + ",}\\s*$");
        block = { end, prefix: continuation, code: true };

        return line;
      }

      // A standalone inline tag cannot interrupt a paragraph. Words omits
      // an HTML block entirely, but retains the soft break for an inline tag.
      if (
        !/^ {0,3}</.test(body) ||
        renderToHtml(body, { skipHtml: true }).length ||
        (above &&
          !prefix &&
          renderToHtml(above + "\n" + body, { skipHtml: true }).length !==
            renderToHtml(above, { skipHtml: true }).length)
      ) {
        previous = body;

        return line;
      }

      const raw = /^ {0,3}<(pre|script|style|textarea)(?:\s|>|$)/i.exec(body);
      const end = raw ? new RegExp("</" + raw[1] + ">", "i") : /^ {0,3}<!--/.test(body) ? /-->/ : /^\s*$/;
      block = { end, prefix: continuation, code: false };
    }

    if (block.end.test(body)) block = undefined;

    return block || body.trim() ? prefix + hide(body) : line;
  });

  // Keep angle destinations and autolinks. Quoted attributes can span lines
  // and can contain a literal greater-than sign.
  const angle =
    /\]\(\s*<|\]:\s*<|<[a-z][a-z\d+.-]{1,31}:[^<>\s]*>|<[^<>\s@]+@[^<>\s@]+>|<[a-z][\w-]*\s(?:[^<>"']|"[^"]*"|'[^']*')*>|<(?=[a-z!/?])/gi;

  const source = blocks.replace(angle, (part) =>
    part === "<" || /^<[a-z][\w-]*\s/i.test(part) ? hide(part) : part,
  );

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
export function renderMarkdown(text: string, components: Components, user = false, scope?: string) {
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
      const href = url(attrs.get("href"));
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

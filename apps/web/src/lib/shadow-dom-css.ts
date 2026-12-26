function extractAtRule(source: string, ruleName: string, docBlocks: string[]): string {
  let result = "";
  let index = 0;

  while (index < source.length) {
    const start = source.indexOf(ruleName, index);

    if (start === -1) {
      result += source.slice(index);
      break;
    }

    const before = start > 0 ? source[start - 1]! : "";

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
    let quote: string | null = null;

    while (end < source.length) {
      const ch = source[end]!;

      if (quote) {
        if (ch === "\\") {
          end += 2;
          continue;
        }

        if (ch === quote) quote = null;
      } else if (ch === '"' || ch === "'") {
        quote = ch;
      } else if (ch === "{") {
        depth += 1;
      } else if (ch === "}") {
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
}

export type ShadowDomCssResult = {
  scopedCss: string;
  docCss: string;
};

/**
 * Rewrites CSS for open Shadow DOM compatibility while keeping standalone HTML
 * behavior intact:
 * - Extracts `@font-face` and `@property` blocks (ignored by browsers when
 *   only present inside a ShadowRoot) into a companion document stylesheet.
 * - Rewrites `:root[attr]` / `:root.cls` compound selectors to `:is(:root..., .dex-transcript-root...)`
 *   so conditional rules such as `:root[data-chat-width="wide"]` do not leak
 *   unconditionally onto `:host`.
 * - Rewrites bare `:root` selectors to `:host, :root`.
 */
export function hoistShadowDomCss(css: string): ShadowDomCssResult {
  const docBlocks: string[] = [];
  const withoutFonts = extractAtRule(css, "@font-face", docBlocks);
  const withoutProperties = extractAtRule(withoutFonts, "@property", docBlocks);

  const rewritten = withoutProperties
    .replace(
      /:root((?:\[[^\]]+\]|\.[A-Za-z0-9_-]+)+)/g,
      (_match, compound: string) => `:is(:root${compound}, .dex-transcript-root${compound})`,
    )
    .replace(/:root(?![[A-Za-z0-9_#.:-])/g, ":host, :root");

  const docCss = docBlocks.join("\n");

  return {
    scopedCss: docCss ? `${docCss}\n${rewritten}` : rewritten,
    docCss,
  };
}

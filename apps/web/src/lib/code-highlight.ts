import { codeToTokens, cssVariables, isSupportedLanguage } from "@pierre/highlights";

const aliases = new Map([
  ["node", "javascript"],
  ["python3", "python"],
  ["tesc", "glsl"],
  ["tese", "glsl"],
  ["dotnet", "csharp"],
  ["console", "shell"],
  ["shellscript", "shell"],
  ["h", "c"],
  ["hpp", "cpp"],
  ["hh", "cpp"],
  ["hxx", "cpp"],
  ["less", "css"],
]);

function diffAnnotations(line: string) {
  if (/^(?:diff |index |--- |\+\+\+ )/.test(line)) return ["diff-meta"];

  if (line.startsWith("@@")) return ["diff-hunk"];

  if (line.startsWith("+")) return ["diff-add"];

  if (line.startsWith("-")) return ["diff-remove"];

  return [];
}

export function highlightCode(text: string, language = "") {
  const name = language.trim().toLowerCase().replace(/^\./, "");
  const lang = aliases.get(name) ?? name;

  // ANSI strips escape sequences. Code frames must retain every source character.
  if (/^(?:ansi|text|plain|plaintext|txt)$/.test(lang) || !isSupportedLanguage(lang)) return null;

  const source = text.split("\n");
  const { tokens } = codeToTokens(text, { lang, theme: cssVariables });

  if (tokens.length !== source.length) return null;

  const lines = tokens.map((row, index) => ({
    index,
    annotations: lang === "diff" || lang === "patch" ? diffAnnotations(source[index]) : [],
    tokens: row.flatMap(({ content, color }) => {
      // Highlights includes trailing spaces in the preceding token. Keep them outside the theme span.
      const value = content.trimEnd() || content;
      const kind = color?.match(/^var\(--hls-(\w+)/)?.[1];
      const type = kind === "type" ? "class" : kind === "function" || kind === "tag" ? "entity" : kind;
      const token = { type, value };

      return value === content ? [token] : [token, { type: undefined, value: content.slice(value.length) }];
    }),
  }));

  return lines.every((line) => line.tokens.map((token) => token.value).join("") === source[line.index])
    ? lines
    : null;
}

export type HighlightedLine = NonNullable<ReturnType<typeof highlightCode>>[number];

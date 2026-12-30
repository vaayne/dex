#!/usr/bin/env bun
// Hand-written CSS color-source guard (DESIGN.md section 3).
//
// Parses every tracked product stylesheet under apps/web/src with PostCSS
// and rejects literal colors in declaration values: hex, color functions
// with literal channels (rgb/hsl/oklch/lab/lch/color/...), named colors,
// and literal var() fallbacks. Semantic references stay legal: var(--...)
// (including var() fallbacks to other vars), currentColor, transparent,
// and color-mix() of token references. Generated theme output lives
// outside src/ and is never scanned.
//
// Usage: bun .mise/scripts/check-css-colors.ts [--self-test] [file...]
// With no files, scans all tracked apps/web/src/**/*.css.
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const webRequire = createRequire(join(dirname(fileURLToPath(import.meta.url)), "../../apps/web/package.json"));
const postcss = webRequire("postcss");

const root = join(dirname(fileURLToPath(import.meta.url)), "../..");

const NAMED_COLORS = new Set(
  "aliceblue antiquewhite aqua aquamarine azure beige bisque black blanchedalmond blue blueviolet brown burlywood cadetblue chartreuse chocolate coral cornflowerblue cornsilk crimson cyan darkblue darkcyan darkgoldenrod darkgray darkgreen darkgrey darkkhaki darkmagenta darkolivegreen darkorange darkorchid darkred darksalmon darkseagreen darkslateblue darkslategray darkslategrey darkturquoise darkviolet deeppink deepskyblue dimgray dimgrey dodgerblue firebrick floralwhite forestgreen fuchsia gainsboro ghostwhite gold goldenrod gray green greenyellow grey honeydew hotpink indianred indigo ivory khaki lavender lavenderblush lawngreen lemonchiffon lightblue lightcoral lightcyan lightgoldenrodyellow lightgray lightgreen lightgrey lightpink lightsalmon lightseagreen lightskyblue lightslategray lightslategrey lightsteelblue lightyellow lime limegreen linen magenta maroon mediumaquamarine mediumblue mediumorchid mediumpurple mediumseagreen mediumslateblue mediumspringgreen mediumturquoise mediumvioletred midnightblue mintcream mistyrose moccasin navajowhite navy oldlace olive olivedrab orange orangered orchid palegoldenrod palegreen paleturquoise palevioletred papayawhip peachpuff peru pink plum powderblue purple rebeccapurple red rosybrown royalblue saddlebrown salmon sandybrown seagreen seashell sienna silver skyblue slateblue slategray slategrey snow springgreen steelblue tan teal thistle tomato turquoise violet wheat white whitesmoke yellow yellowgreen".split(
    " ",
  ),
);

const COLOR_FUNCTIONS = new Set([
  "rgb",
  "rgba",
  "hsl",
  "hsla",
  "oklch",
  "oklab",
  "lab",
  "lch",
  "hwb",
  "color",
  "device-cmyk",
]);

const HEX = /^#[0-9a-fA-F]{3,8}$/;
const NUMBER = /^[+-]?(\d|\.\d)/;

type CSSFunction = { type: "function"; name: string; inner: string };
type Token = CSSFunction | { type: "word" | "separator"; text: string };

// Split a declaration value into word, function, and separator tokens,
// respecting nested parentheses and quoted strings.
function tokenize(value: string): Token[] {
  const tokens: Token[] = [];
  let current = "";
  let quote = "";

  const flush = () => {
    if (current) tokens.push({ type: "word", text: current });
    current = "";
  };

  for (let i = 0; i < value.length; i++) {
    const ch = value[i];

    if (quote) {
      current += ch;
      if (ch === quote && value[i - 1] !== "\\") quote = "";
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
      current += ch;
      continue;
    }
    if (ch === "(") {
      const { inner, end } = readParens(value, i);
      tokens.push({ type: "function", name: current.trim().toLowerCase(), inner });
      i = end;
      current = "";
      continue;
    }
    if (ch === "," || ch === "/") {
      flush();
      tokens.push({ type: "separator", text: ch });
      continue;
    }
    if (/\s/.test(ch)) {
      flush();
      continue;
    }
    current += ch;
  }
  flush();

  return tokens;
}

function readParens(value: string, start: number) {
  let depth = 0;
  let quote = "";

  for (let i = start; i < value.length; i++) {
    const ch = value[i];

    if (quote) {
      if (ch === quote && value[i - 1] !== "\\") quote = "";
      continue;
    }
    if (ch === '"' || ch === "'") quote = ch;
    else if (ch === "(") depth++;
    else if (ch === ")") {
      depth--;
      if (depth === 0) return { inner: value.slice(start + 1, i), end: i };
    }
  }
  return { inner: value.slice(start + 1), end: value.length };
}

function literalIn(tokens: Token[]): string {
  for (const token of tokens) {
    if (token.type === "word") {
      if (HEX.test(token.text)) return token.text;
      if (NAMED_COLORS.has(token.text.toLowerCase())) return token.text;
    } else if (token.type === "function") {
      const hit = literalInFunction(token);
      if (hit) return hit;
    }
  }
  return "";
}

function literalInFunction(fn: CSSFunction): string {
  const inner = tokenize(fn.inner);

  if (fn.name === "var" || fn.name === "color-mix") return literalIn(inner);

  if (COLOR_FUNCTIONS.has(fn.name)) {
    // Literal channels live before an optional "/" alpha separator;
    // a numeric alpha over var() channels stays legal.
    const slash = inner.findIndex((t) => t.type === "separator" && t.text === "/");
    const channels = slash === -1 ? inner : inner.slice(0, slash);

    for (const token of channels) {
      if (token.type === "word" && (NUMBER.test(token.text) || HEX.test(token.text) || NAMED_COLORS.has(token.text.toLowerCase())))
        return `${fn.name}(${fn.inner.trim()})`;
      if (token.type === "function") {
        const hit = literalInFunction(token);
        if (hit) return hit;
      }
    }
    return "";
  }

  return literalIn(inner);
}

function violationsInValue(value: string) {
  const hits = [];
  const seen = new Set();

  for (const token of tokenize(value)) {
    let hit = "";

    if (token.type === "word") {
      if (HEX.test(token.text) || NAMED_COLORS.has(token.text.toLowerCase())) hit = token.text;
    } else if (token.type === "function") {
      hit = literalInFunction(token);
    }
    if (hit && !seen.has(hit)) {
      seen.add(hit);
      hits.push(hit);
    }
  }
  return hits;
}

const SELF_TEST = [
  ["1px solid red", true],
  ["linear-gradient(var(--card), red)", true],
  ["rebeccapurple", true],
  ["color(display-p3 1 0 0)", true],
  ["#00000030", true],
  ["rgb(0 0 0 / 0.5)", true],
  ["var(--knob, red)", true],
  ["color-mix(in oklab, red 50%, var(--card))", true],
  ["var(--card)", false],
  ["color-mix(in oklab, var(--sidebar) 60%, transparent)", false],
  ["linear-gradient(var(--card), var(--border))", false],
  ["0 0 0 1px var(--border), 0 1px 2px var(--dex-shadow-sm)", false],
  ["currentColor", false],
  ["1px solid transparent", false],
  ["rgb(var(--foreground-rgb) / 0.5)", false],
  ["var(--knob, var(--card))", false],
];

function runSelfTest() {
  let failures = 0;

  for (const [value, shouldFail] of SELF_TEST) {
    const failed = violationsInValue(value).length > 0;

    if (failed !== shouldFail) {
      console.error(`self-test: ${JSON.stringify(value)} expected fail=${shouldFail}, got fail=${failed}`);
      failures++;
    }
  }
  if (failures) process.exit(1);
  console.log(`css-colors self-test: ${SELF_TEST.length} cases pass`);
}

const args = process.argv.slice(2);

if (args.includes("--self-test")) {
  runSelfTest();
  process.exit(0);
}

const files =
  args.length > 0
    ? args
    : execFileSync("git", ["-C", root, "ls-files", "apps/web/src/*.css", "apps/web/src/**/*.css"], {
        encoding: "utf8",
      })
        .split("\n")
        .filter(Boolean)
        .map((file) => join(root, file));

let failures = 0;

for (const file of files) {
  const css = readFileSync(file, "utf8");
  const display = file.startsWith(root) ? file.slice(root.length + 1) : file;

  let tree;
  try {
    tree = postcss.parse(css, { from: file });
  } catch (error) {
    console.error(`${display}: CSS parse error: ${error.message}`);
    failures++;
    continue;
  }
  tree.walkDecls((decl) => {
    for (const hit of violationsInValue(decl.value)) {
      console.error(
        `${display}:${decl.source.start.line}:${decl.source.start.column}: literal color "${hit}" in ${decl.prop}: ${decl.value}`,
      );
      failures++;
    }
  });
}

if (failures) {
  console.error(`css-colors: ${failures} literal color(s) in hand-written CSS; use generated semantic tokens`);
  process.exit(1);
}
console.log(`css-colors: ${files.length} stylesheet(s) clean`);

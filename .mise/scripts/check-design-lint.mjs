// Design lint: statically decidable Dex design rules for Web (TSX/CSS) and
// native Go. Docs explain the rules; this checker enforces them. Numeric
// sources are shared, never re-typed here: type sizes, radii, and motion
// durations come from apps/web/theme/tokens.json (the same file the theme
// generator reads), spacing follows the 4px grid in DESIGN.md.
//
// Web rules (TSX and CSS under apps/web/src, tests exempt as fixtures):
//   font-size / font-weight / line-height arbitrary values and CSS literals
//   spacing and sizing arbitrary values off the 4px grid (px or rem)
//   arbitrary border radii
//   arbitrary motion (animate/duration/ease values in classes, raw durations
//     or easings in CSS; durations must be generated --dex-duration-* vars)
//   banned inline-style properties and numeric inline sizes
//   hand-set data-emphasis / data-slot="button" outside ui/button.tsx
//   outline-none without a focus-visible replacement (stock ui/ exempt)
// Native rules (apps/native Go, tests and generated tokens exempt):
//   FontSize literals outside widgets.go (use shellSizes(cx) token sizes)
//   numeric FontWeight literals
//   Width/Height/Min*/Max* core.Pt literals off the 4px grid
//   CornerRadius literals outside the token radii (dot halves excepted)
//   LineHeight literals off the 4px grid
//
// Usage: node .mise/scripts/check-design-lint.mjs [--native|--self-test]
// Wired into .mise/scripts/check-web and .mise/scripts/check-native-colors,
// so `mise run check` locally and PR CI run the identical rules.
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

// A Git hook can set GIT_WORK_TREE to "." before check-web changes directories.
const root = join(dirname(fileURLToPath(import.meta.url)), "../..");
const tokens = JSON.parse(readFileSync(`${root}/apps/web/theme/tokens.json`, "utf8"));
const sizes = tokens.meta.sizes;
const tokenFontSizes = new Set(
  Object.values(sizes)
    .flatMap((tier) =>
      Object.entries(tier)
        .filter(([key]) => /^(title-lg|title|body|detail|section|caption)$/.test(key))
        .map(([, value]) => value),
    )
    .filter((value) => typeof value === "number"),
);
const tokenRadii = new Set(
  Object.values(sizes)
    .flatMap((tier) =>
      Object.entries(tier)
        .filter(([key]) => key.startsWith("radius-"))
        .map(([, value]) => value),
    )
    .filter((value) => typeof value === "number"),
);
const tokenDurations = new Set(tokens.meta.motion?.durations ?? []);

const violations = [];
function report(file, line, rule, detail, fix) {
  violations.push({ file, line, rule, detail, fix });
}

function trackedFiles(patterns) {
  const out = execFileSync(
    "git",
    ["ls-files", "--cached", "--others", "--exclude-standard", "--", ...patterns],
    { encoding: "utf8", cwd: root },
  );
  return out.split("\n").filter(Boolean);
}

// A multiple-of-4 check shared by the px and rem forms. rem converts at the
// 16px root the Tailwind scale is built on; em is relative to local font
// size, so it can never prove grid compliance and is always rejected.
function gridViolation(raw) {
  const value = raw.trim();
  if (/^(calc|min|max|clamp|var|env)\(/.test(value)) return null;
  let m = /^([0-9]*\.?[0-9]+)px$/.exec(value);
  if (m) return Number(m[1]) % 4 === 0 ? null : `${value} is off the 4px spacing grid`;
  m = /^([0-9]*\.?[0-9]+)rem$/.exec(value);
  if (m) return (Number(m[1]) * 16) % 4 === 0 ? null : `${value} is off the 4px spacing grid`;
  if (/^[0-9]*\.?[0-9]+(vw|vh|dvw|dvh|svw|svh|lvw|lvh|lh|%)$/.test(value)) return "relative-length";
  if (/^[0-9]*\.?[0-9]+em$/.test(value)) return "em-length";
  return `unsupported arbitrary length ${value}`;
}

const SPACING_PREFIX =
  "(?:p[xytrbl]?|m[xytrbl]?|gap(?:-[xy])?|space-[xy]|inset(?:-[xy])?|top|right|bottom|left|scroll-m[xytrbl]?|scroll-p[xytrbl]?|translate-[xy])";
const SIZE_PREFIX = "(?:w|h|min-w|max-w|min-h|max-h|size|basis)";

function checkArbitraryLengths(file, text, kind, lineNo) {
  const prefix = kind === "spacing" ? SPACING_PREFIX : SIZE_PREFIX;
  const re = new RegExp(`(^|[\\s"'\\\`])((?:[a-z-]+:)*-?${prefix})-\\[([^\\]]+)\\]`, "g");
  for (const match of text.matchAll(re)) {
    const [, , cls, raw] = match;
    const problem = gridViolation(raw);
    if (!problem) continue;
    const relative = problem === "relative-length" || problem === "em-length";
    if (relative && kind === "size" && !raw.includes("em")) continue;
    if (relative && kind === "size") {
      report(file, lineNo, `${kind}-arbitrary`, `${cls}-[${raw}]: em lengths cannot be grid-checked`, "use the Tailwind scale, a generated dex size, or a px/rem multiple of 4");
      continue;
    }
    report(
      file,
      lineNo,
      `${kind}-arbitrary`,
      `${cls}-[${raw}]: ${problem}`,
      "use the spacing scale (p-4, gap-2, …) or an arbitrary px/rem multiple of 4",
    );
  }
}

const INLINE_BANNED_PROPS = [
  "fontSize", "fontWeight", "lineHeight", "letterSpacing", "color",
  "background", "backgroundColor", "borderColor", "borderRadius",
  "transition", "animation", "boxShadow",
];

function checkInlineStyles(file, text) {
  for (const style of text.matchAll(/(?<![\w-])style\s*=\s*\{\s*\{/g)) {
    const start = style.index + style[0].length;
    let depth = 1;
    // Ignore braces inside strings and comments when finding the object end.
    const tokens = /"(?:\\[\s\S]|[^"\\])*"|'(?:\\[\s\S]|[^'\\])*'|`(?:\\[\s\S]|[^`\\])*`|\/\*[\s\S]*?\*\/|\/\/[^\n]*|[{}]/g;
    tokens.lastIndex = start;
    for (let token; (token = tokens.exec(text)); ) {
      if (token[0] === "{") depth++;
      if (token[0] === "}") depth--;
      if (depth !== 0) continue;

      const body = text.slice(start, token.index);
      const lineNo = text.slice(0, style.index).split("\n").length;
      for (const prop of INLINE_BANNED_PROPS)
        if (new RegExp(`\\b${prop}\\s*:`).test(body))
          report(file, lineNo, "inline-style", `inline style sets ${prop}, bypassing tokens`, "use a semantic utility class or generated token");
      const numeric = /\b(width|height|maxWidth|minWidth|maxHeight|minHeight|top|left|right|bottom|gap|margin[A-Za-z]*|padding[A-Za-z]*)\s*:\s*-?\d/.exec(body);
      if (numeric)
        report(file, lineNo, "inline-style", `inline style sets literal ${numeric[1]}`, "use a utility class or a data-driven variable");
      break;
    }
  }
}

function checkCssMotion(file, text) {
  const css = text.replace(/\/\*[\s\S]*?\*\//g, (comment) => comment.replace(/[^\n]/g, " "));
  for (const match of css.matchAll(/(?:^|(?<=[{;]))[ \t]*((?:animation|transition)(?:-[a-z]+)?\s*:[^;{}]+)/gm)) {
    const declaration = match[1];
    // The reduced-motion kill switch may use the raw 0.01ms duration.
    const durations = [...declaration.matchAll(/(?<![\w-])(\d+(?:\.\d+)?)(ms|s)\b/g)]
      .map((m) => m[0])
      .filter((value) => value !== "0.01ms");
    if (durations.length > 0) {
      const lineNo = css.slice(0, match.index).split("\n").length;
      report(file, lineNo, "motion-arbitrary", `raw duration ${durations.join(", ")} in CSS`, "use a generated --dex-duration-* variable from tokens.json");
    }
  }
}

function checkWebLine(file, line, lineNo, isCss) {
  const inUi = file.includes("/components/ui/");
  const add = (rule, detail, fix) => report(file, lineNo, rule, detail, fix);

  if (!/\.(test)\./.test(file)) {
    if (/\btext-\[/.test(line) || /\[font-size:/.test(line))
      add("font-size-arbitrary", "arbitrary font-size bypasses the type scale", "use a Tailwind text size or text-dex-body/detail/section/title/caption");
    if (/\bfont-\[/.test(line) || /\[font-weight:/.test(line))
      add("font-weight-arbitrary", "arbitrary font-weight bypasses the weight scale", "use font-medium/semibold/bold or font-dex-display");
    if (/\bleading-\[/.test(line) || /\[line-height:/.test(line))
      add("line-height-arbitrary", "arbitrary line-height bypasses the leading scale", "use a Tailwind leading-* utility");
  }

  if (!inUi) {
    checkArbitraryLengths(file, line, "spacing", lineNo);
    checkArbitraryLengths(file, line, "size", lineNo);
    if (/\brounded(?:-[a-z]+)?-\[(?!inherit\])/.test(line))
      add("radius-arbitrary", "arbitrary border radius", "use rounded-dex-group/field or the Tailwind rounded scale");
    if (/animate-\[/.test(line))
      add("motion-arbitrary", "arbitrary animate value carries its own duration/easing", "use a dex-anim-* class from styles.css (durations are generated tokens)");
    if (/\b(duration|ease)-\[/.test(line))
      add("motion-arbitrary", "arbitrary duration/easing", "use a named Tailwind duration-* or a dex-anim-* class");
    if (/^\s*.*\[(animation|transition):/.test(line) || /\[(animation|transition):[^\]]*\d+(ms|s)\b/.test(line))
      add("motion-arbitrary", "arbitrary animation/transition property", "compose motion in styles.css from --dex-duration-* tokens");
    if (/transition-\[[^\]]*\d+(?:ms|s)\b/.test(line))
      add("motion-arbitrary", "duration inside arbitrary transition", "use a named duration-* utility with transition-[property] only");

    if (!file.endsWith(".css")) {
      if (/data-emphasis\s*=/.test(line) && !file.endsWith("components/ui/button.tsx"))
        add("component-bypass", "hand-set data-emphasis outside the Button primitive", "pass variant to Button; it owns the emphasis mapping");
      if (/data-slot\s*=\s*["{]\s*"?button"?/.test(line) && !file.endsWith("components/ui/button.tsx"))
        add("component-bypass", 'hand-set data-slot="button" outside the Button primitive', "use the Button component");
    }
  }

  if (isCss) {
    const motionVar = /var\(--dex-duration-(\d+)\)/.exec(line);
    if (motionVar && !tokenDurations.has(Number(motionVar[1])))
      add("motion-token", `duration token --dex-duration-${motionVar[1]} is not in tokens.json meta.motion`, "add the value to tokens.json meta.motion.durations and regenerate the theme");
    if (/cubic-bezier\(/.test(line) && !file.endsWith("src/styles.css"))
      add("motion-arbitrary", "cubic-bezier easing outside styles.css", "define motion once in styles.css (--ease-out-strong)");
    const fontSize = /font-size\s*:\s*([^;]+);/.exec(line);
    if (fontSize && !fontSize[1].startsWith("var(--dex-") && fontSize[1].trim() !== "16px")
      add("font-size-literal", `CSS font-size: ${fontSize[1].trim()}`, "use var(--dex-body) or a text-dex-* token (16px input guard excepted)");
    const fontWeight = /font-weight\s*:\s*([^;]+);/.exec(line);
    if (fontWeight && !fontWeight[1].startsWith("var(--"))
      add("font-weight-literal", `CSS font-weight: ${fontWeight[1].trim()}`, "use var(--dex-weight-name) or font-dex-display");
    const lineHeight = /line-height\s*:\s*([^;]+);/.exec(line);
    if (lineHeight && !lineHeight[1].startsWith("var(") && !/^\d(?:\.\d+)?$/.test(lineHeight[1].trim()))
      add("line-height-literal", `CSS line-height: ${lineHeight[1].trim()}`, "use a unitless ratio in styles.css or a leading-* utility");
  }
}

function checkFocus(file, text) {
  // outline-none must be paired with a focus-visible treatment in the same
  // element, otherwise keyboard focus disappears. Programmatic-focus targets
  // are exempt by design: tabIndex={-1} landmarks/headings (skip links, page
  // titles, question cards), overlay panels that receive focus themselves
  // (*Content primitives), and non-interactive elements never take focus.
  let i = 0;
  while (i < text.length) {
    const start = text.indexOf("<", i);
    if (start < 0) break;
    let depth = 0;
    let end = -1;
    for (let j = start + 1; j < text.length; j++) {
      const ch = text[j];
      if (ch === "{") depth++;
      else if (ch === "}") depth--;
      else if (ch === ">" && depth === 0) { end = j; break; }
    }
    if (end < 0) break;
    const tag = text.slice(start, end + 1);
    i = end + 1;
    if (!/outline-none/.test(tag) || /focus-visible/.test(tag)) continue;
    const nameMatch = /^<([A-Za-z][A-Za-z0-9.]*)/.exec(tag);
    const name = nameMatch ? nameMatch[1] : "";
    if (/tabIndex=\{-1\}|tabIndex="-1"/.test(tag)) continue;
    if (/^(main|section|h[1-6])$/.test(name)) continue;
    if (/(Dialog|Popover|Drawer)Content/.test(name)) continue;
    const focusable = /^(button|a|input|select|textarea)$/.test(name) || /tabIndex=\{(0|[1-9])\}/.test(tag);
    if (!focusable) continue;
    const lineNo = text.slice(0, start).split("\n").length;
    report(file, lineNo, "focus-outline", "outline-none without focus-visible in the same element", "add focus-visible:ring-2 focus-visible:ring-ring (or use Button/Input primitives)");
  }
}

function checkWebFile(file, text) {
  const isCss = file.endsWith(".css");
  text.split("\n").forEach((line, i) => checkWebLine(file, line, i + 1, isCss));
  if (isCss) checkCssMotion(file, text);
  else if (!file.includes("/components/ui/")) {
    checkInlineStyles(file, text);
    checkFocus(file, text);
  }
}

function runWeb() {
  const files = trackedFiles(["apps/web/src"]).filter((f) => /\.(ts|tsx|css)$/.test(f));
  for (const file of files) {
    if (/\.test\.(ts|tsx)$/.test(file)) continue;
    checkWebFile(file, readFileSync(`${root}/${file}`, "utf8"));
  }
}

function checkNativeLine(file, line, lineNo) {
  const add = (rule, detail, fix) => report(file, lineNo, rule, detail, fix);
  if (!file.endsWith("widgets.go")) {
    const fontSize = /FontSize\s*:\s*(\d+)/.exec(line);
    if (fontSize)
      add("native-font-size", `FontSize: ${fontSize[1]} literal bypasses the generated sizes`, "use shellSizes(cx).Body/Detail/Caption/Section or ui.Type*");
  }
  if (/FontWeight\s*[:=]\s*\d/.test(line))
    add("native-font-weight", "numeric FontWeight literal", "use ui.Medium/Semibold/Bold or sizes.WeightName");
  for (const [, field, value] of line.matchAll(/(MinWidth|MinHeight|MaxWidth|MaxHeight|Width|Height)\s*[:=]\s*core\.Pt\((\d+)\)/g)) {
    // A 1pt rule is a platform hairline (dividers), not a layout size.
    const points = Number(value);
    if (points !== 1 && points % 4 !== 0)
      add("native-size-grid", `${field} core.Pt(${value}) is off the 4pt grid`, "round to a multiple of 4 or use a shellSizes token");
  }
  const radius = /CornerRadius\s*:\s*(\d+)/.exec(line);
  if (radius) {
    const n = Number(radius[1]);
    // Capsule/dot geometry: a radius of exactly half an on-line Pt dimension
    // (round dots, capsule bars) is derived, not a free numeric radius.
    const isDotHalf = [...line.matchAll(/core\.Pt\((\d+)\)/g)].some((m) => Number(m[1]) === n * 2);
    if (!tokenRadii.has(n) && !isDotHalf)
      add("native-radius", `CornerRadius: ${n} is not a generated radius`, "use sizes.RadiusRow/RadiusField/RadiusGroup or a dot half-diameter");
  }
  const leading = /LineHeight\s*:\s*(\d+)/.exec(line);
  if (leading && Number(leading[1]) % 4 !== 0)
    add("native-line-height", `LineHeight: ${leading[1]} is off the 4pt grid`, "use a multiple of 4");
}

function runNative() {
  const files = trackedFiles(["apps/native"]).filter(
    (f) => f.endsWith(".go") && !f.endsWith("_test.go") && !f.endsWith("internal/theme/tokens_gen.go"),
  );
  for (const file of files) {
    const lines = readFileSync(`${root}/${file}`, "utf8").split("\n");
    lines.forEach((line, i) => checkNativeLine(file, line, i + 1));
  }
}

const selfTestCases = [
  // [mode, code, shouldFail]
  ["web", `<p className="text-[13px]">x</p>`, true],
  ["web", `<p className="text-sm text-dex-body">x</p>`, false],
  ["web", `<p className="font-[560]">x</p>`, true],
  ["web", `<p className="leading-[1.4] font-dex-display">x</p>`, true],
  ["web", `<div className="mt-[13px]" />`, true],
  ["web", `<div className="mt-[12px] p-[1rem] gap-[2.5rem]" />`, false],
  ["web", `<div className="p-[10%]" />`, true],
  ["web", `<div className="max-w-[85vw] w-[50%]" />`, false],
  ["web", `<div className="w-[2em]" />`, true],
  ["web", `<div className="rounded-[9px]" />`, true],
  ["web", `<div className="rounded-dex-group" />`, false],
  ["web", `<div className="animate-[pop-in_160ms_ease_both]" />`, true],
  ["web", `<div className="dex-anim-pop-sm duration-150" />`, false],
  ["web", `style={{ fontSize: 13 }}`, true],
  ["web", `<p style={{
    fontSize: 13
  }}>x</p>`, true],
  ["web", `<p style={{
    width: \`\${usage.pct}%\`
  }}>x</p>`, false],
  ["web", `style={{ width: w.value + "%" }}`, false],
  ["web", `style={{ maxWidth: 390 }}`, true],
  ["web", `<span data-emphasis="accent" />`, true],
  ["css", `.a { font-size: 13px; }`, true],
  ["css", `.a { font-size: var(--dex-body); }`, false],
  ["css", `.a { animation: pop 160ms ease-out; }`, true],
  ["css", `.a { transition: width var(--dex-duration-240), opacity 240ms; }`, true],
  ["css", `.a {
    transition:
      opacity 240ms;
  }`, true],
  ["css", `.a {
    transition:
      opacity var(--dex-duration-160);
  }`, false],
  ["css", `.a { animation: pop var(--dex-duration-160) ease-out; }`, false],
  ["css", `.a { animation: pop var(--dex-duration-999) ease-out; }`, true],
  ["css", `@media (prefers-reduced-motion: reduce) { * { transition-duration: 0.01ms !important; } }`, false],
  ["native", `core.Text{Content: "x", Style: core.Style{FontSize: 13}}`, true],
  ["native", `core.Text{Content: "x", Style: core.Style{FontSize: sizes.Body}}`, false],
  ["native", `core.Style{FontWeight: 600}`, true],
  ["native", `core.Style{MaxWidth: core.Pt(110)}`, true],
  ["native", `core.Style{MaxWidth: core.Pt(112)}`, false],
  ["native", `core.Style{Width: core.Pt(16), Height: core.Pt(18)}`, true],
  ["native", `core.Style{Width: core.Pt(16), Height: core.Pt(20)}`, false],
  ["native", `core.Style{Width: core.Pt(12), CornerRadius: 6}`, false],
  ["native", `core.Style{CornerRadius: 7}`, true],
  ["native", `core.Style{FontSize: sizes.Body, LineHeight: 19}`, true],
  ["native", `core.Style{Width: core.Pt(1), Height: core.Pt(16)}`, false],
  ["native", `core.Style{Height: core.Pt(4), CornerRadius: 2}`, false],
];

function runSelfTest() {
  let failures = 0;
  for (const [mode, code, shouldFail] of selfTestCases) {
    violations.length = 0;
    if (mode === "css") checkWebFile("apps/web/src/styles.css", code);
    else if (mode === "web") checkWebFile("apps/web/src/components/probe.tsx", code);
    else checkNativeLine("apps/native/probe.go", code, 1);
    const failed = violations.length > 0;
    if (failed !== shouldFail) {
      failures++;
      console.error(`self-test ${failed ? "unexpected FAIL" : "unexpected PASS"} (${mode}): ${code} -> ${JSON.stringify(violations)}`);
    }
  }
  // Focus is a multi-line tag rule; exercise it directly.
  violations.length = 0;
  checkFocus("apps/web/src/components/probe.tsx", `<button className="outline-none">x</button>`);
  if (violations.length === 0) { failures++; console.error("self-test focus: outline-none without focus-visible passed"); }
  violations.length = 0;
  checkFocus("apps/web/src/components/probe.tsx", `<button className="outline-none focus-visible:ring-2">x</button>`);
  if (violations.length > 0) { failures++; console.error("self-test focus: paired focus-visible failed"); }
  if (failures > 0) {
    console.error(`check-design-lint self-test: ${failures} case(s) wrong`);
    process.exit(1);
  }
  console.log(`check-design-lint self-test: ${selfTestCases.length + 2} cases ok`);
}

const mode = process.argv[2];
if (mode === "--self-test") runSelfTest();
else if (mode === "--native") runNative();
else if (mode === undefined) runWeb();
else {
  console.error("Usage: check-design-lint.mjs [--native|--self-test]");
  process.exit(2);
}

if (mode !== "--self-test") {
  violations.sort((a, b) => a.file.localeCompare(b.file) || a.line - b.line || a.rule.localeCompare(b.rule));
  for (const v of violations) console.error(`${v.file}:${v.line}: ${v.rule}:${v.detail} — use: ${v.fix}`);
  console.error(`check-design-lint: ${violations.length} violation(s)`);
  process.exit(violations.length > 0 ? 1 : 0);
}

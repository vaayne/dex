// Design lint: statically decidable Dex design rules for Web (TSX/CSS) and
// native Go. Docs explain the rules; this checker enforces them. Numeric
// sources are shared, never re-typed here: radii and motion
// durations come from apps/web/theme/tokens.json (the same file the theme
// generator reads).
//
// Spacing follows the Adobe Spectrum 2 layout spacing tokens (geometric
// scale 1, 2, 4, 6, 8, 12, 16, 20, 24, 32, 40, 48, 56, 64, 80, 96), not a
// 4px linear grid: Spectrum explicitly rejects fixed-grid multiples.
// Literal px/rem spacing must land on that token set. Tailwind numeric
// spacing utilities additionally allow Dex's two component steps
// (10px = *-2.5, 14px = *-3.5): Spectrum component spacing is calculated
// per component, so those two half-steps are a recorded Dex component
// rule (DESIGN.md E9), never layout spacing. Component *sizes* (width,
// height, icon boxes, touch targets, content measures) keep Dex's
// documented 4px measures (E7); they are not Spectrum spacing tokens.
//
// Web rules (TSX and CSS under apps/web/src, tests exempt as fixtures):
//   font-size / font-weight / line-height arbitrary values and CSS literals
//   spacing, sizing, and radii in Tailwind utilities and style declarations
//   shadow-card emphasis outside the three floating surfaces matched in
//     floatingShadowCard (provider-models listbox, jump-to-latest button,
//     activity island); in-flow containers separate by background
//     step, hairline border, or spacing instead
//   arbitrary motion (animate/duration/ease values in classes, raw durations
//     or easings in CSS; durations must be generated --dex-duration-* vars)
//   banned inline-style properties and numeric inline sizes
//   hand-set data-emphasis / data-slot="button" outside ui/button.tsx
//   outline-none without a focus-visible replacement on focusable elements
// Native rules (apps/native Go, tests and generated tokens exempt):
//   FontSize literals outside widgets.go (use shellSizes(cx) token sizes)
//   numeric FontWeight literals
//   Gap and numeric Padding literals off the Spectrum layout token set
//   Width/Height/Min*/Max* core.Pt literals off the 4px grid
//   CornerRadius literals outside the token radii (dot halves excepted)
//   LineHeight literals off the 4px grid
//
// Usage: bun .mise/scripts/check-design-lint.ts [--native|--self-test|--self-test-native]
// Wired into .mise/scripts/check-web and .mise/scripts/check-native-colors,
// so `mise run check` locally and PR CI run the identical rules.
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

// A Git hook can set GIT_WORK_TREE to "." before check-web changes directories.
const root = join(dirname(fileURLToPath(import.meta.url)), "../..");
const tokens = JSON.parse(readFileSync(`${root}/apps/web/theme/tokens.json`, "utf8"));
const sizes = tokens.meta.sizes;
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

type Violation = { file: string; line: number; rule: string; detail: string; fix: string };
const violations: Violation[] = [];
function report(file: string, line: number, rule: string, detail: string, fix: string) {
  violations.push({ file, line, rule, detail, fix });
}

function trackedFiles(patterns: string[]) {
  const out = execFileSync(
    "git",
    ["ls-files", "--cached", "--others", "--exclude-standard", "--", ...patterns],
    { encoding: "utf8", cwd: root },
  );
  return out.split("\n").filter((file) => file && existsSync(`${root}/${file}`));
}

const SPACING = /^(?:padding|margin|scroll-(?:margin|padding)|inset|gap|translate)(?:-|$)|^(?:top|right|bottom|left|column-gap|row-gap)$/;
const SIZE = /^(?:(?:min|max)-)?(?:width|height|inline-size|block-size)$|^(?:flex-basis|size)$/;
const RADIUS = /^border(?:-[a-z]+)*-radius$/;
const TW_SPACING = /^(?:[pm][xytrblse]?|gap(?:-[xy])?|space-[xy]|inset(?:-[xyse])?|start|end|top|right|bottom|left|scroll-[mp][xytrblse]?|translate(?:-[xyz])?)$/;
const TW_SIZE = /^(?:(?:min|max)-)?[wh]$|^(?:size|basis)$/;
const TW_RADIUS = /^rounded(?:-[trblse]{1,2})?$/;
const STATIC_FUNCTION = /^(?:calc|min|max|clamp|var|env|fit-content|--spacing)\(/;

let ts, postcss;
function loadWebParsers() {
  const requireWeb = createRequire(join(root, "apps/web/package.json"));
  ts = requireWeb("typescript");
  postcss = requireWeb("postcss");
}

// Spectrum 2 layout spacing tokens (https://spectrum.adobe.com/foundations/layout-and-structure/spacing/layout-spacing).
const S2_SPACING = new Set([1, 2, 4, 6, 8, 12, 16, 20, 24, 32, 40, 48, 56, 64, 80, 96]);
// Tailwind numeric spacing may also use Dex's component half-steps (DESIGN.md E9).
const TW_SPACING_PX = new Set([0, ...S2_SPACING, 10, 14]);

function lengthProblem(value, kind, property) {
  if (STATIC_FUNCTION.test(value) || /^--[\w-]+$/.test(value)) return;
  const length = /^([+-]?(?:\d*\.)?\d+)([a-z%]*)$/i.exec(value);
  if (!length) {
    if (/^(?:auto|none|normal|min-content|max-content|fit-content|stretch|inherit|initial|unset|revert(?:-layer)?)$/.test(value)) return;
    return "unsupported length";
  }
  const number = Number(length[1]);
  const unit = length[2].toLowerCase();
  if (number === 0 && !unit) return;
  if (unit === "px" || unit === "rem") {
    const px = unit === "rem" ? number * 16 : number;
    if (kind === "spacing") {
      // Negative offsets (inset, margin, translate) are sized by magnitude.
      if (S2_SPACING.has(Math.abs(px))) return;
      return "off the Spectrum 2 layout spacing tokens (1, 2, 4, 6, 8, 12, 16, 20, 24, 32, 40, 48, 56, 64, 80, 96px)";
    }
    if (px % 4 === 0 || (kind === "radius" && tokenRadii.has(px))) return;
    return "off the 4px grid";
  }
  if (kind === "size" && /^(?:[dls]?v[wh]|lh|%)$/.test(unit)) return;
  // Percentage offsets position an element relative to its container or itself.
  if (unit === "%" && /^(?:top|right|bottom|left|start|end|translate|inset)(?:-|$)/.test(property)) return;
  return "unsupported length unit";
}

function checkLengths(add, kind, property, value) {
  // Radius may have separate horizontal and vertical sizes.
  const values = kind === "radius" ? postcss.list.split(value, [" ", "\t", "\r", "\n", "/"]) : postcss.list.space(value);
  for (const part of values) {
    const problem = lengthProblem(part, kind, property);
    if (problem)
      add(`${kind}-literal`, `${property}: ${part} is ${problem}`, kind === "spacing"
        ? "use a Spectrum 2 layout spacing token (2/4/6/8/12/16/20/24/32px) or a generated token"
        : "use the spacing scale, a generated token, or a px/rem multiple of 4");
  }
}

function layoutKind(property) {
  if (SPACING.test(property)) return "spacing";
  if (SIZE.test(property)) return "size";
  if (RADIUS.test(property)) return "radius";
}

function utilityName(candidate) {
  let start = 0;
  let depth = 0;
  for (let i = 0; i < candidate.length; i++) {
    const char = candidate[i];
    if (char === "\\") i++;
    else if (char === "[") depth++;
    else if (char === "]") depth--;
    else if (char === ":" && depth === 0) start = i + 1;
  }
  return candidate.slice(start).replace(/^!|!$/g, "");
}

function checkClasses(add, value, file = "") {
  for (const candidate of value.split(/\s+/)) {
    // Colons inside arbitrary variants, properties, and values are literal.
    const cls = utilityName(candidate);
    if (/^text-\[|^\[font-size:/.test(cls))
      add("font-size-arbitrary", "arbitrary font-size bypasses the type scale", "use a Tailwind text size or text-dex-body/detail/section/title/caption");
    if (/^font-\[|^\[font-weight:/.test(cls))
      add("font-weight-arbitrary", "arbitrary font-weight bypasses the weight scale", "use font-medium/semibold/bold or font-dex-display");
    if (/^leading-\[|^\[line-height:/.test(cls))
      add("line-height-arbitrary", "arbitrary line-height bypasses the leading scale", "use a Tailwind leading-* utility");

    if (/^(?:animate|duration|ease|delay)-\[|^\[(?:animation|transition)(?:-[a-z]+)?:/.test(cls) || /^transition-\[.*\d(?:ms|s)\b/.test(cls))
      add("motion-arbitrary", `${candidate} uses arbitrary motion`, "compose motion in styles.css from --dex-duration-* tokens");
    const duration = /^(?:animate-)?(?:duration|delay)-(\d+(?:\.\d+)?)$/.exec(cls);
    if (duration && Number(duration[1]) !== 0 && !tokenDurations.has(Number(duration[1])))
      add("motion-token", `${candidate} is absent from tokens.json meta.motion.durations`, "use a duration from tokens.json meta.motion");

    if (cls === "shadow-card" && !floatingShadowCard(file, value))
      add("emphasis-shadow", "shadow-card emphasizes an in-flow container", "separate with a background step, hairline border, or spacing; shadow-card is reserved for the floating surfaces matched in floatingShadowCard");
    const arbitraryProperty = /^\[([a-z-]+):(.+)\]$/.exec(cls);
    const arbitraryValue = /^-?([a-z-]+)-\[(.+)\]$/.exec(cls);
    const numeric = /^-?([a-z-]+)-(\d+(?:\.\d+)?)$/.exec(cls);
    const [, name, raw] = arbitraryProperty ?? arbitraryValue ?? numeric ?? [];
    if (!name) continue;
    const kind = arbitraryProperty ? layoutKind(name) :
      TW_SPACING.test(name) ? "spacing" : TW_SIZE.test(name) ? "size" : TW_RADIUS.test(name) ? "radius" : undefined;
    if (!kind) continue;
    if (kind === "radius") {
      if (raw !== "inherit" && !/^(?:var\(|--[\w-]+$)/.test(raw))
        add("radius-arbitrary", `${candidate} uses an arbitrary radius`, "use rounded-dex-group/field or the Tailwind rounded scale");
    } else if (numeric && kind === "spacing") {
      if (!TW_SPACING_PX.has(Number(raw) * 4))
        add("spacing-literal", `${candidate} is off the Spectrum 2 layout spacing tokens and Dex component steps (10/14px)`, "use a spacing step from the Spectrum token set (2/4/6/8/12/16/20/24/32px) or a Dex component step (2.5/3.5)");
    } else if (numeric) {
      // Tailwind's named scale includes half steps (2px) for component sizes.
      if (Number(raw) * 2 % 1 !== 0)
        add(`${kind}-literal`, `${candidate} is off the Tailwind half-step scale`, "use a whole or half-step Tailwind spacing utility");
    } else {
      checkLengths(add, kind, name, raw.replace(/(?<!\\)_/g, " "));
    }
  }
}

const CSS_EXCEPTIONS = new Map([
  // WKWebView zooms when a smaller text field receives focus.
  [':is(input, textarea, select, [contenteditable]:not([contenteditable="false"]))', new Map([["font-size", "16px"]])],
  // The caret aligns with the active prose line and uses a thin stroke.
  [".stream-caret", new Map([
    ["width", "2px"], ["height", "1.05em"], ["margin-left", "1.5px"], ["translate", "0 -0.5px"], ["border-radius", "1px"],
  ])],
  // The working indicator uses a 15px circular ring.
  [".dex-spinner", new Map([["width", "15px"], ["height", "15px"], ["border-radius", "50%"]])],
  // The default Switch track uses optical dimensions. Its touch target is separate.
  ['[data-slot="switch"][data-size="default"]', new Map([["width", "38px"], ["height", "22px"]])],
]);
const STYLES_CSS = "apps/web/src/styles.css";

function checkCss(file, text, atLine) {
  const css = postcss.parse(text, { from: file });
  css.walkAtRules("apply", (rule) => checkClasses(atLine(rule.source.start.line), rule.params, file));
  css.walkDecls((decl) => {
    const { value, parent } = decl;
    const property = decl.prop.toLowerCase();
    const add = atLine(decl.source.start.line);
    const kind = layoutKind(property);
    if (file === STYLES_CSS && parent.type === "rule" && CSS_EXCEPTIONS.get(parent.selector)?.get(property) === value) return;
    if (kind) checkLengths(add, kind, property, value);
    for (const [, duration] of value.matchAll(/var\(\s*--dex-duration-(\d+)\s*[,)]/g))
      if (!tokenDurations.has(Number(duration)))
        add("motion-token", `duration token --dex-duration-${duration} is not in tokens.json meta.motion`, "use a duration from tokens.json meta.motion");
    if (/^(?:animation|transition)(?:-|$)/.test(property)) {
      for (const [, duration, unit] of value.matchAll(/(?<![\w.-])([+-]?(?:\d*\.)?\d+)(ms|s)\b/gi)) {
        // Reduced motion still needs a transition end event.
        const reducedMotion = duration === "0.01" && unit === "ms" &&
          /^(?:animation|transition)-duration$/.test(property) && value === "0.01ms" &&
          parent.parent?.name === "media" && parent.parent.params === "(prefers-reduced-motion: reduce)";
        if (Number(duration) !== 0 && !reducedMotion)
          add("motion-arbitrary", `raw duration ${duration}${unit} in CSS`, "use a generated --dex-duration-* variable from tokens.json");
      }
    }
    if (/cubic-bezier\(/.test(value) && file !== STYLES_CSS)
      add("motion-arbitrary", "cubic-bezier easing outside styles.css", "define motion once in styles.css (--ease-out-strong)");
    if (property === "font-size" && !value.startsWith("var(--dex-"))
      add("font-size-literal", `CSS font-size: ${value}`, "use var(--dex-body) or a text-dex-* token (16px input guard excepted)");
    const inFontFace = parent.type === "atrule" && parent.name.toLowerCase() === "font-face";
    if (property === "font-weight" && !inFontFace && !value.startsWith("var(--"))
      add("font-weight-literal", `CSS font-weight: ${value}`, "use var(--dex-weight-name) or font-dex-display");
    if (property === "line-height" && !value.startsWith("var(") && !/^\d(?:\.\d+)?$/.test(value))
      add("line-height-literal", `CSS line-height: ${value}`, "use a unitless ratio in styles.css or a leading-* utility");
  });
}

const INLINE_BANNED = /^(?:fontSize|fontWeight|lineHeight|letterSpacing|color|background|backgroundColor|borderColor|borderRadius|(?:transition|animation)(?:Duration|Delay|TimingFunction)?|boxShadow)$/;
const UI = "apps/web/src/components/ui/";
// These Base UI popups receive programmatic focus. Their controls show focus.
const FOCUS_POPUPS = new Map([
  [`${UI}dialog.tsx`, "DialogPrimitive.Popup"],
  [`${UI}drawer.tsx`, "DrawerPrimitive.Popup"],
  [`${UI}dropdown-menu.tsx`, "MenuPrimitive.Popup"],
]);

function unwrap(node) {
  while (ts.isParenthesizedExpression(node) || ts.isAsExpression(node) || ts.isSatisfiesExpression(node))
    node = node.expression;
  return node;
}

function checkInlineStyles(addAt, expression) {
  const object = unwrap(expression);
  if (ts.isConditionalExpression(object)) {
    checkInlineStyles(addAt, object.whenTrue);
    checkInlineStyles(addAt, object.whenFalse);
    return;
  }
  if (!ts.isObjectLiteralExpression(object)) return;
  for (const prop of object.properties) {
    if (ts.isSpreadAssignment(prop)) checkInlineStyles(addAt, prop.expression);
    if (!ts.isPropertyAssignment(prop)) continue;
    const name = ts.isComputedPropertyName(prop.name) ? prop.name.expression : prop.name;
    if (!ts.isIdentifier(name) && !ts.isStringLiteral(name)) continue;
    if (ts.isComputedPropertyName(prop.name) && ts.isIdentifier(name)) continue;
    const key = name.text;
    const add = addAt(prop);
    if (INLINE_BANNED.test(key)) {
      add("inline-style", `inline style sets ${key}, bypassing tokens`, "use a semantic utility class or generated token");
      continue;
    }
    const property = key.replace(/[A-Z]/g, (letter) => `-${letter.toLowerCase()}`);
    const kind = layoutKind(property);
    if (!kind) continue;
    const value = unwrap(prop.initializer);
    if (ts.isNumericLiteral(value) ||
      (ts.isPrefixUnaryExpression(value) && ts.isNumericLiteral(value.operand))) {
      add("inline-style", `inline style sets literal ${key}`, "use a utility class or a data-driven variable");
    } else if (ts.isStringLiteralLike(value)) {
      checkLengths(add, kind, property, value.text);
    }
  }
}

function checkFocus(file, tag, node, source, add) {
  const props = node.attributes.properties.filter(ts.isJsxAttribute);
  const classes = props.find((prop) => prop.name.getText(source) === "className")?.initializer?.getText(source);
  if (!classes || !/\boutline-none\b/.test(classes) || /(?:^|[\s"'`])focus-visible:/.test(classes)) return;
  const tabIndex = props.find((prop) => prop.name.getText(source) === "tabIndex")?.initializer?.getText(source);
  if (/^(?:\{-1\}|["']-1["'])$/.test(tabIndex) || /^(?:main|section|h[1-6])$/.test(tag)) return;
  if (/^(?:Dialog|Popover|Drawer)Content$/.test(tag)) return;
  if (FOCUS_POPUPS.get(file) === tag) return;
  const focusable = /^(?:[Bb]utton|a|[Ii]nput|select|[Tt]extarea)$|\.(?:Trigger|Input|Textarea|Popup)$/.test(tag) ||
    /^(?:\{[0-9]+\}|["'][0-9]+["'])$/.test(tabIndex);
  if (focusable)
    add("focus-outline", "outline-none without focus-visible in the same element", "add focus-visible:ring-2 focus-visible:ring-ring (or use Button/Input primitives)");
}

// The only shadow-card surfaces that float above content, matched by file
// plus the class context that makes them floating. Anything else in these
// files (and every other file, ui/ included) is in-flow emphasis and fails.
const FLOATING_SHADOW_CARD = [
  // Provider model listbox popover.
  ["apps/web/src/components/provider-models.tsx", /max-h-(?:44|60) overflow-y-auto/],
  // Floating "Jump to latest" button over the transcript.
  ["apps/web/src/routes/session.tsx", /size-11 rounded-full/],
  // Floating session activity island pill above the composer.
  ["apps/web/src/components/session-monitors.tsx", /max-w-\[min\(100%,490px\)\] rounded-full/],
];
function floatingShadowCard(file, classValue) {
  return FLOATING_SHADOW_CARD.some(([allowedFile, context]) => allowedFile === file && context.test(classValue));
}

function checkWebFile(file, text) {
  const atLine = (line) => (rule, detail, fix) => report(file, line, rule, detail, fix);
  if (file.endsWith(".css")) {
    checkCss(file, text, atLine);
    return;
  }
  const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
  const addAt = (node) => atLine(source.getLineAndCharacterOfPosition(node.getStart(source)).line + 1);
  const hostReader = [
    "lib/native-host.ts",
    "lib/session.ts",
    "lib/session-stream.ts",
    "components/shell.tsx",
    "components/workspace-settings.tsx",
    "routes/quick-ask.tsx",
    "main.tsx",
  ].some((path) => file === `apps/web/src/${path}`);
  function visit(node) {
    if (!hostReader && ts.isImportDeclaration(node) && /\/native-host$/.test(node.moduleSpecifier.text)) {
      const imports = node.importClause?.namedBindings;
      const restricted = [
        "hostPlatform",
        "isNativeMac",
        "isNativeMobile",
        "isNativeWorkspace",
        "isNativeThinShell",
        "hasNativeBridge",
        "nativePlatformLabel",
        "hostCapabilities",
      ];
      if (imports && (ts.isNamespaceImport(imports) ||
        imports.elements.some((item) => restricted.includes((item.propertyName ?? item.name).text))))
        addAt(node)("host-capabilities", "platform or shell details outside shell code", "use useHostFeatures()");
    }
    if (ts.isStringLiteralLike(node) || ts.isTemplateHead(node) || ts.isTemplateMiddle(node) || ts.isTemplateTail(node))
      checkClasses(addAt(node), node.text, file);
    if (ts.isJsxAttribute(node)) {
      const name = node.name.getText(source);
      const add = addAt(node);
      const expr = node.initializer && ts.isJsxExpression(node.initializer) && node.initializer.expression;
      const value = expr ? unwrap(expr) : node.initializer;
      if (name === "style" && value) checkInlineStyles(addAt, value);
      if (file !== `${UI}button.tsx` &&
        (name === "data-emphasis" || (name === "data-slot" && value && ts.isStringLiteralLike(value) && value.text === "button")))
        add("component-bypass", `hand-set ${name} outside the Button primitive`, "use the Button component");
    }
    if (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node))
      checkFocus(file, node.tagName.getText(source), node, source, addAt(node));
    ts.forEachChild(node, visit);
  }
  visit(source);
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
  if (file !== "apps/native/widgets.go") {
    const fontSize = /FontSize\s*:\s*(\d+)/.exec(line);
    if (fontSize)
      add("native-font-size", `FontSize: ${fontSize[1]} literal bypasses the generated sizes`, "use shellSizes(cx).Body/Detail/Caption/Section or ui.Type*");
  }
  if (/FontWeight\s*[:=]\s*\d/.test(line))
    add("native-font-weight", "numeric FontWeight literal", "use ui.Medium/Semibold/Bold or sizes.WeightName");
  for (const [, field, value] of line.matchAll(/(MinWidth|MinHeight|MaxWidth|MaxHeight|Width|Height)\s*[:=]\s*core\.Pt\((\d+(?:\.\d+)?)\)/g)) {
    // Dividers use 1pt or one physical pixel on a 2x display (Quick Ask).
    const points = Number(value);
    if (points !== 0.5 && points !== 1 && points % 4 !== 0)
      add("native-size-grid", `${field} core.Pt(${value}) is off the 4pt grid`, "round to a multiple of 4 or use a shellSizes token");
  }
  for (const [, field, value] of line.matchAll(/(Gap|Padding)\s*:\s*(\d+(?:\.\d+)?)/g)) {
    if (!S2_SPACING.has(Number(value)) && Number(value) !== 0)
      add("native-spacing", `${field}: ${value} is off the Spectrum 2 layout spacing tokens`, "use a layout spacing token (1/2/4/6/8/12/16/20/24/32) or a named variable");
  }
  for (const [, fn, args] of line.matchAll(/core\.(All|Symmetric)\(([^)]*)\)/g)) {
    for (const value of args.matchAll(/\d+(?:\.\d+)?/g)) {
      if (!S2_SPACING.has(Number(value[0])) && Number(value[0]) !== 0)
        add("native-spacing", `core.${fn}(${value[0]}) is off the Spectrum 2 layout spacing tokens`, "use a layout spacing token (1/2/4/6/8/12/16/20/24/32) or a named variable");
    }
  }
  for (const [, field, value] of line.matchAll(/(Top|Bottom|Left|Right)\s*:\s*(\d+(?:\.\d+)?)/g)) {
    if (!/Padding|Edges/.test(line)) break;
    if (!S2_SPACING.has(Number(value)) && Number(value) !== 0)
      add("native-spacing", `Edges ${field}: ${value} is off the Spectrum 2 layout spacing tokens`, "use a layout spacing token (1/2/4/6/8/12/16/20/24/32) or a named variable");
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

const selfTestCases: ["native" | "web" | "css", string, boolean, string?][] = [
  // [mode, code, shouldFail]
  ["web", 'import { hostPlatform as platform } from "../lib/native-host"', true],
  ["web", 'import { hostCapabilities } from "../lib/native-host"', true],
  ["web", 'import { isNativeWorkspace } from "../lib/native-host"', true],
  ["web", 'import { isNativeMac } from "../lib/native-host"', true],
  ["web", 'import { isNativeMobile } from "../lib/native-host"', true],
  ["web", 'import { hasNativeBridge } from "../lib/native-host"', true],
  ["web", 'import { nativePlatformLabel } from "../lib/native-host"', true],
  ["web", 'import * as host from "../lib/native-host"', true],
  ["web", 'import { useHostFeatures } from "../lib/native-host"', false],
  ["web", 'import { hostCapabilities } from "../lib/native-host"', false, "apps/web/src/components/shell.tsx"],
  ["web", 'import { isNativeThinShell } from "../lib/native-host"', false, "apps/web/src/routes/quick-ask.tsx"],
  ["web", `<p className="text-[13px]">x</p>`, true],
  ["web", `<p className="text-[15px]">x</p>`, true],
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
  ["web", `<div className="dex-anim-pop-sm duration-160" />`, false],
  ["web", `<p style={{ fontSize: 13 }} />`, true],
  ["web", `<p style={{
    fontSize: 13
  }}>x</p>`, true],
  ["web", `<p style={{
    width: \`\${usage.pct}%\`
  }}>x</p>`, false],
  ["web", `<p style={{ width: w.value + "%" }} />`, false],
  ["web", `<p style={{ maxWidth: 390 }} />`, true],
  ["web", `<span data-emphasis="accent" />`, true],
  ["css", `.a { font-size: 13px; }`, true],
  ["css", `.a { font-size: 16px; }`, true],
  ["css", `:is(input, textarea, select, [contenteditable]:not([contenteditable="false"])) { font-size: 16px; }`, false],
  ["css", `.a { font-size: var(--dex-body); }`, false],
  ["css", `@font-face { font-family: "Geist Fallback"; src: local("Arial"); font-weight: 100 900; }`, false],
  ["css", `.a { font-weight: 500; }`, true],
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
  ["web", `<button className="p-[13px]" />`, true, `${UI}button.tsx`],
  ["web", `<button className="rounded-[9px]" />`, true, `${UI}button.tsx`],
  ["web", `<button className="outline-none" />`, true, `${UI}button.tsx`],
  ["web", `<button className="outline-none focus-visible:ring-2" data-emphasis="accent" />`, false, `${UI}button.tsx`],
  ["web", `<button data-emphasis="accent" />`, true, `${UI}toggle.tsx`],
  ["web", `<MenuPrimitive.Popup className="outline-none" />`, false, `${UI}dropdown-menu.tsx`],
  ["web", `<MenuPrimitive.Popup className="outline-none" />`, true, `${UI}button.tsx`],
  ["web", `<DialogPrimitive.Popup className="outline-none" />`, false, `${UI}dialog.tsx`],
  ["web", `<DrawerPrimitive.Popup className="outline-none" />`, false, `${UI}drawer.tsx`],
  ["web", `<p style={{ padding: "13px" }} />`, true, `${UI}button.tsx`],
  ["web", `<p style={{ padding: "13px" }} />`, true, "apps/web/src/routes/a.tsx"],
  ["web", `<p style={open ? { padding: "13px" } : {}} />`, true],
  ["web", `<p style={{ ...{ transitionDuration: "347ms" } }} />`, true],
  ["web", `<p style={{ padding: "12px", top: "50%" }} className="translate-x-[-50%]" />`, false],
  ["web", `<p style={{ padding: \`4px 13px\` }} />`, true],
  ["web", `<p style={{
    padding: 13
  }} />`, true],
  ["web", `<p style={{ padding: "4px var(--gap)", width: "85vw" }} />`, false],
  ["web", `<p className="p-3.25" />`, true],
  ["web", `<p className="sm:data-[state=open]:w-3.25!" />`, true],
  ["web", `<p className="[&>div]:[padding:4px_13px]" />`, true],
  ["web", `<p className="[border-radius:9px]" />`, true],
  ["web", `<p className="hover:[max-width:85vw] p-3.5 rounded-[inherit] -translate-x-1/2" />`, false],
  ["web", `<p className="motion-safe:duration-347" />`, true],
  ["web", `<p className="data-[state=open]:animate-duration-347" />`, true],
  ["web", `<p className="duration-160 motion-reduce:duration-0" />`, false],
  ["css", `.x { padding: 13px; }`, true],
  ["css", `.x { @apply p-3.25; }`, true],
  ["css", `.x { @apply p-3.5 duration-150; }`, false],
  ["css", `.x { border-radius: 9px; }`, true],
  ["css", `.x { margin: 4px 0.875rem; }`, true],
  ["css", `.x { border-radius: 8px / 4px 9px; }`, true],
  ["css", `.x {
    padding: 4px var(--gap);
    border-radius: 8px / 4px 12px;
    transition-duration: 0s;
  }`, false],
  ["css", `.stream-caret { width: 2px; height: 1.05em; margin-left: 1.5px; translate: 0 -0.5px; border-radius: 1px; }
    .dex-spinner { width: 15px; height: 15px; border-radius: 50%; }`, false],
  ["css", `.stream-caret { width: 3px; }`, true],
  ["css", `.dex-spinner { width: 15px; }`, true, "apps/web/src/components/ui/probe.css"],
  ["css", `.dex-spinner, .x { width: 15px; }`, true],
  ["css", `[data-slot="switch"][data-size="default"] { width: 38px; height: 22px; }`, false],
  ["css", `[data-slot="switch"][data-size="default"] { width: 38px; }`, true, "apps/web/src/components/ui/probe.css"],
  ["css", `[data-slot="switch"][data-size="default"] { width: 39px; }`, true],
  ["css", `[data-slot="switch"][data-size="default"], .x { height: 22px; }`, true],
  ["css", `.stream-caret { padding: 3px; }`, true],
  ["web", `<div className="mt-[6px] gap-[2px] p-[1px]" />`, false],
  ["web", `<div className="mt-[10px]" />`, true],
  ["web", `<div className="mt-[14px]" />`, true],
  ["web", `<div className="p-2.5 px-3.5" />`, false],
  ["web", `<div className="p-4.5" />`, true],
  ["web", `<div className="gap-7" />`, true],
  ["web", `<div className="gap-8 space-y-6" />`, false],
  ["web", `<div className="shadow-pane shadow-inset-card shadow-composer shadow-primary font-display" />`, false],
  ["web", `<div className="shadow-card" />`, true],
  ["web", `<section className="shadow-card">Content</section>`, true, "apps/web/src/routes/session.tsx"],
  ["web", `<section className="shadow-card">Content</section>`, true, `${UI}card.tsx`],
  ["web", `<div className="shadow-card" />`, true, "apps/web/src/components/provider-models.tsx"],
  ["web", `<div className="max-h-44 overflow-y-auto rounded-md bg-card py-1 shadow-card" />`, false, "apps/web/src/components/provider-models.tsx"],
  ["web", `<div className="max-h-60 overflow-y-auto rounded-md bg-card py-1 shadow-card" />`, false, "apps/web/src/components/provider-models.tsx"],
  ["web", `<button className="pointer-events-auto size-11 rounded-full shadow-card" />`, false, "apps/web/src/routes/session.tsx"],
  ["web", `<div className="w-fit max-w-[min(100%,490px)] rounded-full shadow-card" />`, false, "apps/web/src/components/session-monitors.tsx"],
  ["web", `<div className="max-w-[min(100%,490px)] rounded-full shadow-card" />`, true, "apps/web/src/components/provider-models.tsx"],
  ["css", `.a { padding: 6px; margin: 2px; }`, false],
  ["css", `.a { inset: 0 auto 0 -8px; }`, false],
  ["css", `.a { inset: auto 0 -13px; }`, true],
  ["css", `.a { padding: 10px; }`, true],
  ["css", `.a { padding: 14px; }`, true],
  ["native", `core.Style{Gap: 6}`, false],
  ["native", `core.Style{Gap: 3}`, true],
  ["native", `core.Style{Padding: core.All(10)}`, true],
  ["native", `core.Style{Padding: core.Symmetric(12, 16)}`, false],
  ["native", `core.Style{Padding: core.Edges{Top: 4, Bottom: 10}}`, true],
  ["native", `core.Text{Content: "x", Style: core.Style{FontSize: 13}}`, true],
  ["native", `core.Text{Content: "x", Style: core.Style{FontSize: sizes.Body}}`, false],
  ["native", `core.Style{FontWeight: 600}`, true],
  ["native", `core.Style{MaxWidth: core.Pt(110)}`, true],
  ["native", `core.Style{Height: core.Pt(12.5)}`, true],
  ["native", `core.Style{Height: core.Pt(0.5)}`, false],
  ["native", `core.Style{MaxWidth: core.Pt(112)}`, false],
  ["native", `core.Style{Width: core.Pt(16), Height: core.Pt(18)}`, true],
  ["native", `core.Style{Width: core.Pt(16), Height: core.Pt(20)}`, false],
  ["native", `core.Style{Width: core.Pt(12), CornerRadius: 6}`, false],
  ["native", `core.Style{CornerRadius: 7}`, true],
  ["native", `core.Style{FontSize: sizes.Body, LineHeight: 19}`, true],
  ["native", `core.Style{Width: core.Pt(1), Height: core.Pt(16)}`, false],
  ["native", `core.Style{Height: core.Pt(4), CornerRadius: 2}`, false],
];

function runSelfTest(nativeOnly: boolean) {
  let failures = 0;
  let count = 0;
  for (const [mode, code, shouldFail, path] of selfTestCases) {
    if (nativeOnly && mode !== "native") continue;
    count++;
    violations.length = 0;
    if (mode === "css") checkWebFile(path ?? STYLES_CSS, code);
    else if (mode === "web") checkWebFile(path ?? "apps/web/src/components/probe.tsx", code);
    else checkNativeLine("apps/native/probe.go", code, 1);
    const failed = violations.length > 0;
    if (failed !== shouldFail) {
      failures++;
      console.error(`self-test ${failed ? "unexpected FAIL" : "unexpected PASS"} (${path ?? mode}): ${code} -> ${JSON.stringify(violations)}`);
    }
  }
  if (failures > 0) {
    console.error(`check-design-lint self-test: ${failures} case(s) wrong`);
    process.exit(1);
  }
  console.log(`check-design-lint self-test: ${count} cases ok`);
}

const mode = process.argv[2];
if (mode === "--self-test-native") runSelfTest(true);
else if (mode === "--native") runNative();
else if (mode === undefined || mode === "--self-test") {
  loadWebParsers();
  if (mode === "--self-test") runSelfTest(false);
  else runWeb();
}
else {
  console.error("Usage: check-design-lint.ts [--native|--self-test|--self-test-native]");
  process.exit(2);
}

if (mode === undefined || mode === "--native") {
  violations.sort((a, b) => a.file.localeCompare(b.file) || a.line - b.line || a.rule.localeCompare(b.rule));
  for (const v of violations) console.error(`${v.file}:${v.line}: ${v.rule}: ${v.detail}. ${v.fix}`);
  console.error(`check-design-lint: ${violations.length} violation(s)`);
  process.exit(violations.length > 0 ? 1 : 0);
}

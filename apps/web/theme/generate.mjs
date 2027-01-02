// oxlint-disable require-readable-spacing
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";
import * as radix from "@radix-ui/colors";

const source = "apps/web/theme/tokens.json";

const {
  cssVars,

  meta: { native, shadows, sizes, motion },
} = JSON.parse(readFileSync(source, "utf8"));

const { light, dark } = cssVars;

const roles = [
  "sidebar",

  "background",

  "foreground",

  "card",

  "popover",

  "accent",

  "sidebar-accent",

  "border",

  "input",

  "muted-foreground",

  "primary",

  "primary-foreground",

  "ring",

  "red",

  "orange",

  "green",

  "green-solid",

  "orange-solid",

  "red-solid",
  "overlay",
  "overlay-soft",
  "blue-solid",
  "overlay-strong",
];

// Resolve the only accepted source values: official Radix steps (solid or alpha).
function alphaChannels(value) {
  const hex = /^#([0-9a-f]{8})$/i.exec(value);

  const rgba = /^rgba\((\d+), (\d+), (\d+), ([\d.]+)\)$/.exec(value);

  return hex
    ? [
        parseInt(hex[1].slice(0, 2), 16),
        parseInt(hex[1].slice(2, 4), 16),
        parseInt(hex[1].slice(4, 6), 16),
        parseInt(hex[1].slice(6, 8), 16) / 255,
      ]
    : rgba
      ? [Number(rgba[1]), Number(rgba[2]), Number(rgba[3]), Number(rgba[4])]
      : null;
}

function compositeAlpha(value, background) {
  const channels = alphaChannels(value);

  if (!channels) throw new Error(`Unsupported Radix alpha color: ${value}`);

  const bg = /^#([\da-f]{6})$/i.exec(background);

  if (!bg) throw new Error(`Alpha colors require a solid background: ${background}`);

  const base = [0, 2, 4].map((i) => parseInt(bg[1].slice(i, i + 2), 16));

  return `#${channels
    .slice(0, 3)
    .map((v, i) =>
      Math.round(v * channels[3] + base[i] * (1 - channels[3]))
        .toString(16)
        .padStart(2, "0"),
    )
    .join("")}`;
}

// Split an alpha Radix value into its raw sRGB channels and alpha, so native
// overlay roles keep real transparency instead of a pre-composited solid.
function alphaParts(value) {
  const channels = alphaChannels(value);

  if (!channels) throw new Error(`Unsupported Radix alpha color: ${value}`);

  return {
    rgb: channels
      .slice(0, 3)
      .map((v) => v.toString(16).padStart(2, "0"))
      .join(""),
    alpha: Number(channels[3].toFixed(3)),
  };
}

const radixReference =
  /^(?<palette>(?:gray|indigo|green|amber|red|blue|gold|tomato|crimson|jade)A?|blackA|whiteA)\.(?<step>\d+)$/;

function resolve(color, darkMode = false, background = "#ffffff", composite = false) {
  const match = radixReference.exec(color);

  if (!match) throw new Error(`Unsupported theme color reference: ${color}`);

  const { palette: scale, step: digits } = match.groups;
  const step = Number(digits);

  if (step < 1 || step > 12) throw new Error(`Unsupported Radix color step: ${color}`);

  const alpha = scale.endsWith("A");

  const base = alpha ? scale.slice(0, -1) : scale;

  // blackA and whiteA ship one official alpha scale for both modes; there is
  // no Dark variant to invent for them.
  const paletteName =
    base === "black" || base === "white" ? scale : base + (darkMode ? "Dark" : "") + (alpha ? "A" : "");

  const palette = radix[paletteName];

  const value = palette?.[scale + digits];

  if (!value) throw new Error(`Unsupported Radix color step: ${color}`);

  if (!composite || !/^(?:#(?:[\da-f]{8})|rgba\()/i.test(value)) return value;

  return compositeAlpha(value, background);
}

function srgb(color, darkMode = false, background = "ffffff") {
  const value = resolve(color, darkMode, background, true);

  const out = value.slice(1).toLowerCase();

  if (!/^[\da-f]{6}$/.test(out))
    throw new Error(`Native color must resolve to 6-digit sRGB: ${color} -> ${value}`);

  return out;
}

// Overlay roles keep their alpha on native (they sit over arbitrary content),
// unlike solid roles which composite over the canvas background.
const alphaNativeRoles = ["overlay", "overlay-soft", "overlay-strong"];

function nativeValue(role, colors, darkMode, background) {
  const value = resolve(colors[role], darkMode);

  if (alphaNativeRoles.includes(role)) {
    const { rgb, alpha } = alphaParts(value);

    return [`0x${rgb}`, alpha];
  }

  return [`0x${srgb(colors[role], darkMode, background)}`, null];
}

const roleRules = {
  surfaces: ["sidebar", "background", "card", "popover"],

  wells: ["accent", "secondary", "muted"],

  borders: ["border", "sidebar-border"],

  text: ["foreground", "muted-foreground", "green", "orange", "red", "sidebar-accent-foreground"],
};

function assertSchema(colors, darkMode) {
  const step = (role) => Number(radixReference.exec(colors[role])?.groups.step ?? 0);

  if (!/^blackA\.\d+$/.test(colors.overlay))
    throw new Error("overlay must use a blackA alpha step in both modes");

  if (!new RegExp(`^${darkMode ? "whiteA" : "blackA"}\\.\\d+$`).test(colors["overlay-soft"]))
    throw new Error(
      `overlay-soft must use ${darkMode ? "whiteA" : "blackA"} in ${darkMode ? "dark" : "light"}`,
    );

  if (!/^blackA\.\d+$/.test(colors["overlay-strong"]))
    throw new Error("overlay-strong must use a blackA alpha step in both modes");

  for (const role of [
    "vibrant-border",
    "vibrant-muted",
    "vibrant-accent",
    "vibrant-card",
    "vibrant-muted-foreground",
  ])
    if (!new RegExp(`^${darkMode ? "whiteA" : "blackA"}\\.\\d+$`).test(colors[role]))
      throw new Error(`${role} must use ${darkMode ? "whiteA" : "blackA"} in ${darkMode ? "dark" : "light"}`);

  const paper = darkMode ? "whiteA.12" : "gold.1";

  if (colors.paper !== paper) throw new Error(`paper must use ${paper} in ${darkMode ? "dark" : "light"}`);

  if (colors["destructive-foreground"] !== "gold.1")
    throw new Error("destructive-foreground must use gold.1");

  for (const role of roleRules.wells)
    if (!/^gold\.[2-5]$/.test(colors[role])) throw new Error(`${role} must use a solid gold.2-5 well`);

  if (!/^(?:gold\.[2-5]|tomato\.3)$/.test(colors["sidebar-accent"]))
    throw new Error("sidebar-accent must use gold.2-5 or tomato.3");

  for (const role of roleRules.borders)
    if (!/^gold(?:A)?\.6$/.test(colors[role])) throw new Error(`${role} must use gold.6 or goldA.6`);

  if (!/^gold(?:A)?\.7$/.test(colors.input)) throw new Error("input must use gold.7 or goldA.7");

  for (const role of ["primary", "sidebar-primary", "destructive"])
    if (step(role) < 9 || step(role) > 11) throw new Error(`${role} must use step 9-11`);

  if (!/^whiteA\.(?:1[0-2]|[1-9])$/.test(colors["primary-highlight"]))
    throw new Error("primary-highlight must use whiteA.1-12");

  for (const role of ["green-solid", "orange-solid", "red-solid", "blue-solid"])
    if (step(role) !== 9) throw new Error(`${role} must use step 9`);

  for (const role of roleRules.text)
    if (step(role) < 11 || step(role) > 12) throw new Error(`${role} must use step 11-12`);

  for (const role of roleRules.surfaces)
    if (!/^gold\.[1-5]$/.test(colors[role])) throw new Error(`${role} must use a Radix gold.1-5 step`);

  const lum = (role) => {
    const c = resolve(colors[role], darkMode);

    const v = c
      .slice(1)
      .match(/../g)
      .map((x) => parseInt(x, 16) / 255)
      .map((x) => (x <= 0.04045 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4));

    return 0.2126 * v[0] + 0.7152 * v[1] + 0.0722 * v[2];
  };

  // Layering follows the gold steps. The card and popover may share a step.
  if (darkMode) {
    if (!(
      step("sidebar") < step("background") &&
      step("background") < step("card") &&
      step("card") <= step("popover")
    ))
      throw new Error("dark sidebar, background, and card must use three rising gold steps");

    if (!(
      lum("sidebar") <= lum("background") &&
      lum("background") < lum("card") &&
      lum("card") <= lum("popover")
    ))
      throw new Error("dark surface luminance order is invalid");
  } else {
    if (!(
      step("background") > step("sidebar") &&
      step("sidebar") > step("card") &&
      step("card") >= step("popover")
    ))
      throw new Error("light background, sidebar, card, and popover must use falling gold steps");

    if (!(
      lum("popover") >= lum("card") &&
      lum("card") >= lum("sidebar") &&
      lum("sidebar") >= lum("background")
    ))
      throw new Error("light surface luminance order is invalid");
  }

  if (resolve(colors.sidebar, darkMode) === resolve(colors.background, darkMode))
    throw new Error(`${darkMode ? "dark" : "light"} sidebar and background must be distinguishable layers`);
}

assertSchema(light, false);

assertSchema(dark, true);

const tokens = Object.keys(light);

if (
  tokens.length !== Object.keys(dark).length ||
  tokens.some((role) => !Object.hasOwn(dark, role) || !/^[a-z][a-z0-9-]*$/.test(role)) ||
  roles.some((role) => !Object.hasOwn(light, role))
)
  throw new Error("The light and dark themes must define the same roles, including those used by native Dex");

// The source defines the alpha colors. The generator defines the stack geometry.
function shadowStep(name, darkMode, layerCount = 1) {
  const entry = shadows?.[name];

  const configured = entry?.[darkMode ? "dark" : "light"] ?? entry;

  const steps = Array.isArray(configured) ? configured : [configured];

  if (
    steps.length !== layerCount ||
    steps.some((step) => !/^(?:blackA|whiteA|goldA|tomatoA)\.(?:1[0-2]|[1-9])$/.test(step ?? ""))
  ) {
    const layers = layerCount === 1 ? "one alpha step" : "two alpha steps";
    throw new Error(
      `meta.shadows.${name} must configure exactly ${layers} (blackA/whiteA/goldA/tomatoA 1-12)`,
    );
  }

  return steps.map((step) => {
    const value = resolve(step, darkMode);

    if (!value.startsWith("#")) return value;

    const [red, green, blue, alpha] = alphaChannels(value);

    return `rgba(${red}, ${green}, ${blue}, ${Number(alpha.toFixed(5))})`;
  });
}

function shadowVars(darkMode) {
  const step = (name, count) => shadowStep(name, darkMode, count);
  const [cardContact, cardAmbient] = step("card", 2);
  const [raised] = step("raised");
  const [sm] = step("sm");
  const [lg] = step("lg");
  const [xl] = step("xl");
  const [paneAmbient, paneContact] = step("pane", 2);
  const [insetCardAmbient, insetCardContact] = step("inset-card", 2);
  const [composerAmbient, composerContact] = step("composer", 2);
  const [primaryHighlight, primaryAmbient] = step("primary", 2);
  const [secondary] = step("secondary");
  const [switchTrack] = step("switch-track");
  const [switchHighlight, switchAmbient] = step("switch-on", 2);
  const [switchThumb] = step("switch-thumb");
  const [input] = step("input");

  return [
    `  --dex-shadow-card:\n    0 0 0 1px var(--border), 0 1px 2px ${cardContact}, 0 10px 28px -12px ${cardAmbient};`,
    `  --dex-shadow-raised: 0 0 0 1px var(--ring), 0 12px 32px ${raised};`,
    `  --dex-shadow-sm: 0 1px 3px 0 ${sm}, 0 1px 2px -1px ${sm};`,
    `  --dex-shadow-lg: 0 10px 15px -3px ${lg}, 0 4px 6px -4px ${lg};`,
    `  --dex-shadow-xl: 0 20px 25px -5px ${xl}, 0 8px 10px -6px ${xl};`,
    `  --dex-shadow-pane:\n    0 14px 36px -18px ${paneAmbient}, 0 2px 6px ${paneContact}, 0 0 0 1px var(--border);`,
    `  --dex-shadow-inset-card: 0 2px 6px -2px ${insetCardAmbient}, 0 1px 1px ${insetCardContact};`,
    `  --dex-shadow-composer: 0 12px 28px -14px ${composerAmbient}, 0 2px 6px ${composerContact};`,
    `  --dex-shadow-primary: inset 0 1px 0 ${primaryHighlight}, 0 3px 8px -2px ${primaryAmbient};`,
    `  --dex-shadow-secondary: 0 1px 2px ${secondary};`,
    `  --dex-shadow-switch-track: inset 0 1px 2px ${switchTrack};`,
    `  --dex-shadow-switch-on: inset 0 1px 0 ${switchHighlight}, 0 1px 4px ${switchAmbient};`,
    `  --dex-shadow-switch-thumb: 0 1px 3px ${switchThumb};`,
    `  --dex-shadow-input: inset 0 1px 2px ${input};`,
  ].join("\n");
}

function cssBlock(selector, colors, darkMode) {
  return `${selector} {\n${tokens.map((role) => `  --${role}: ${resolve(colors[role], darkMode)};`).join("\n")}\n${shadowVars(darkMode)}\n}`;
}

const field = (role) => role.replace(/(^|-)([a-z])/g, (_, _prefix, letter) => letter.toUpperCase());
const nativeRoles = [...roles, "primary-hover", "primary-pressed"];

const alphaField = (role) => `${field(role)}Alpha`;

const padding = Math.max(
  ...nativeRoles.map((role) => field(role).length + (alphaNativeRoles.includes(role) ? "Alpha".length : 0)),
);

function goPalette(appearance, colors, darkMode) {
  const background = resolve(colors.background, darkMode);

  return `func ${appearance}() Colors {
\treturn Colors{
${nativeRoles
  .map((role) => {
    const [hex, alpha] = nativeValue(role, colors, darkMode, background);

    const line = `\t\t${(field(role) + ":").padEnd(padding + 2)}${hex},`;

    return alpha === null ? line : `${line}\n\t\t${(alphaField(role) + ":").padEnd(padding + 2)}${alpha},`;
  })
  .join("\n")}
\t}
}`;
}

const header = `Code generated from ${source} by mise run generate theme; DO NOT EDIT.`;

const dimensions = Object.keys(sizes.pointer);
const sizeWidth = Math.max(...dimensions.map((key) => field(key).length));

// Motion durations are Web-only: tokens.json lists the allowed millisecond
// values (meta.motion.durations) and the generator emits one CSS variable per
// value. The design lint reads the same JSON list, so there is one duration
// source for styles.css, TSX classes, and the checker (no second table).
function cssMotion() {
  const durations = motion?.durations;

  if (
    !Array.isArray(durations) ||
    durations.length === 0 ||
    durations.some((value) => !Number.isInteger(value) || value < 1 || value > 5000) ||
    new Set(durations).size !== durations.length
  )
    throw new Error("meta.motion.durations must be unique integer milliseconds (1-5000)");

  return `:root {\n${durations
    .slice()
    .sort((a, b) => a - b)
    .map((value) => `  --dex-duration-${value}: ${value}ms;`)
    .join("\n")}\n}`;
}

function cssSizes(selector, tier) {
  const values = dimensions.map((key) => {
    const unit = key.startsWith("weight-") || key.endsWith("-alpha") ? "" : "px";

    return `  --dex-${key}: ${tier[key]}${unit};`;
  });

  return `${selector} {\n${values.join("\n")}\n}`;
}

function goSizes(name, tier) {
  return `func ${name}() Sizes {
\treturn Sizes{
${dimensions.map((key) => `\t\t${(field(key) + ":").padEnd(sizeWidth + 2)}${tier[key]},`).join("\n")}
\t}
}`;
}

const coarseSizes = cssSizes(":root", sizes.touch)
  .split("\n")
  .map((line) => `  ${line}`)
  .join("\n");

const output = {
  "apps/web/theme/tokens.gen.css": `/* ${header} */\n\n${cssBlock(":root", light, false)}\n\n${cssBlock(".dark", dark, true)}\n\n${cssSizes(":root", sizes.pointer)}\n\n@media (pointer: coarse) {\n${coarseSizes}\n}\n\n${cssSizes('[data-density-preview="touch"]', sizes.touch)}\n\n${cssMotion()}\n`,

  "apps/native/internal/theme/tokens_gen.go": `// ${header}

package theme

import "github.com/nsgo-dev/nsgo/core"

type Sizes struct {
${dimensions

  .map((key) => {
    const type = key.startsWith("weight-")
      ? "core.FontWeight"
      : key.endsWith("-alpha")
        ? "float32"
        : "core.Points";

    return `\t${field(key).padEnd(sizeWidth + 1)}${type}`;
  })

  .join("\n")}
}

${goSizes("Pointer", sizes.pointer)}

${goSizes("Touch", sizes.touch)}

// Colors holds the Dex color roles consumed by the native UI, in sRGB.
type Colors struct {
${nativeRoles
  .map((role) =>
    alphaNativeRoles.includes(role)
      ? `\t${field(role).padEnd(padding + 1)}uint32\n\t${alphaField(role).padEnd(padding + 1)}float32`
      : `\t${field(role).padEnd(padding + 1)}uint32`,
  )
  .join("\n")}
}

${goPalette("Light", { ...light, ...native.light }, false)}

${goPalette("Dark", { ...dark, ...native.dark }, true)}
`,
};

for (const [path, expected] of Object.entries(output)) {
  if (process.argv.includes("--check")) {
    let actual;

    try {
      actual = readFileSync(path, "utf8");
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }

    if (actual !== expected) {
      console.error(`${path} is out of date; run mise run generate theme`);
      process.exitCode = 1;
    }
  } else {
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, expected);
  }
}

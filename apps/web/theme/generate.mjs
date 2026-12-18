// oxlint-disable require-readable-spacing
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";
import * as radix from "@radix-ui/colors";

const source = "apps/web/theme/dex-teapot.json";

const {
  cssVars,

  meta: { native, sizes },
} = JSON.parse(readFileSync(source, "utf8"));

const { light, dark } = cssVars;

const roles = [
  "sidebar",

  "background",

  "foreground",

  "card",

  "popover",

  "accent",

  "border",

  "input",

  "muted-foreground",

  "primary",

  "primary-foreground",

  "ring",

  "red",

  "orange",

  "green",
];

// Resolve the only accepted source values: official Radix steps or white.
function resolve(color, darkMode = false, background = "ffffff") {
  if (color === "white") return "#ffffff";

  const match = /^(grayA|indigoA|greenA|amberA|redA|gray|indigo|green|amber|red)\.(\d+)$/.exec(color);

  if (!match) throw new Error(`Unsupported theme color reference: ${color}`);

  const base = match[1].endsWith("A") ? match[1].slice(0, -1) : match[1];

  const palette = radix[base + (darkMode ? "Dark" : "") + (match[1].endsWith("A") ? "A" : "")];

  const value = palette?.[match[1] + match[2]];

  if (!value || !value.startsWith("rgba(")) return value;

  const parts = value.match(/rgba\((\d+), (\d+), (\d+), ([\d.]+)\)/);

  if (!parts) throw new Error(`Unsupported Radix alpha color: ${value}`);

  const bg = background.match(/^#([\da-f]{6})$/i);

  if (!bg) throw new Error(`Alpha colors require a solid background: ${background}`);

  const [r, g, b] = [1, 3, 5].map((i) => parseInt(bg[1].slice(i - 1, i + 1), 16));

  const a = Number(parts[4]);

  return `#${[parts[1], parts[2], parts[3]]
    .map((v, i) =>
      Math.round(Number(v) * a + [r, g, b][i] * (1 - a))
        .toString(16)
        .padStart(2, "0"),
    )
    .join("")}`;
}

function srgb(color, darkMode = false) {
  const value = resolve(color, darkMode);

  return value.slice(1).toLowerCase();
}

const tokens = Object.keys(light);

if (
  tokens.length !== Object.keys(dark).length ||
  tokens.some((role) => !Object.hasOwn(dark, role) || !/^[a-z][a-z0-9-]*$/.test(role)) ||
  roles.some((role) => !Object.hasOwn(light, role))
)
  throw new Error("Teapot light and dark must define the same roles, including those used by native Dex");

function cssBlock(selector, colors, darkMode) {
  return `${selector} {\n${tokens.map((role) => `  --${role}: ${resolve(colors[role], darkMode)};`).join("\n")}\n}`;
}

const field = (role) => role.replace(/(^|-)([a-z])/g, (_, _prefix, letter) => letter.toUpperCase());
const nativeRoles = [...roles, "primary-hover", "primary-pressed"];
const padding = Math.max(...nativeRoles.map((role) => field(role).length));

function goPalette(appearance, colors, darkMode) {
  return `func ${appearance}() Colors {
\treturn Colors{
${nativeRoles.map((role) => `\t\t${(field(role) + ":").padEnd(padding + 2)}0x${srgb(colors[role], darkMode)},`).join("\n")}
\t}
}`;
}

const header = `Code generated from ${source} by mise run generate theme; DO NOT EDIT.`;

const dimensions = Object.keys(sizes.pointer);
const sizeWidth = Math.max(...dimensions.map((key) => field(key).length));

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

const output = {
  "apps/web/theme/tokens.gen.css": `/* ${header} */\n\n${cssBlock(":root", light, false)}\n\n${cssBlock(".dark", dark, true)}\n\n${cssSizes(":root", sizes.pointer)}\n\n${cssSizes(".dex-mobile", sizes.touch)}\n`,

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

// Colors holds the Teapot roles consumed by the native UI, in sRGB.
type Colors struct {
${nativeRoles.map((role) => `\t${field(role).padEnd(padding + 1)}uint32`).join("\n")}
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

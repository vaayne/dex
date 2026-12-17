import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";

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

// Convert OKLCH to linear sRGB through OKLab, then encode to the native 8-bit
// sRGB format. Clip out-of-gamut channels at the sRGB boundary.
function srgb(color) {
  if (/^#[\da-f]{6}$/i.test(color)) return color.slice(1).toLowerCase();

  const match = /^oklch\(([\d.]+) ([\d.]+) ([\d.]+)\)$/.exec(color);

  if (!match) throw new Error(`Unsupported theme color: ${color}`);

  const [lightness, chroma, hue] = match.slice(1).map(Number);
  const radians = (hue * Math.PI) / 180;
  const a = chroma * Math.cos(radians);
  const b = chroma * Math.sin(radians);
  const l = (lightness + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const m = (lightness - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s = (lightness - 0.0894841775 * a - 1.291485548 * b) ** 3;

  const channels = [
    +4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
  ];

  return channels
    .map((value) => {
      const channel = Math.min(1, Math.max(0, value));
      const encoded = channel <= 0.0031308 ? 12.92 * channel : 1.055 * channel ** (1 / 2.4) - 0.055;

      return Math.round(255 * encoded)
        .toString(16)
        .padStart(2, "0");
    })
    .join("");
}

const tokens = Object.keys(light);

if (
  tokens.length !== Object.keys(dark).length ||
  tokens.some((role) => !Object.hasOwn(dark, role) || !/^[a-z][a-z0-9-]*$/.test(role)) ||
  roles.some((role) => !Object.hasOwn(light, role))
)
  throw new Error("Teapot light and dark must define the same roles, including those used by native Dex");

function cssBlock(selector, colors) {
  return `${selector} {\n${tokens.map((role) => `  --${role}: ${colors[role]};`).join("\n")}\n}`;
}

const field = (role) => role.replace(/(^|-)([a-z])/g, (_, _prefix, letter) => letter.toUpperCase());
const nativeRoles = [...roles, "primary-hover", "primary-pressed"];
const padding = Math.max(...nativeRoles.map((role) => field(role).length));

function goPalette(appearance, colors) {
  return `func ${appearance}() Colors {
\treturn Colors{
${nativeRoles.map((role) => `\t\t${(field(role) + ":").padEnd(padding + 2)}0x${srgb(colors[role])},`).join("\n")}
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
  "apps/web/theme/tokens.gen.css": `/* ${header} */\n\n${cssBlock(":root", light)}\n\n${cssBlock(".dark", dark)}\n\n${cssSizes(":root", sizes.pointer)}\n\n${cssSizes(".dex-mobile", sizes.touch)}\n`,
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

${goPalette("Light", { ...light, ...native.light })}

${goPalette("Dark", { ...dark, ...native.dark })}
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

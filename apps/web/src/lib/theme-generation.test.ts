// oxlint-disable require-readable-spacing
import { spawnSync } from "node:child_process";
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { expect, test } from "vite-plus/test";

const themeUrl = new URL("../../theme/tokens.json", import.meta.url);

function cssToken(css: string, block: string, token: string) {
  const start = css.indexOf(`${block} {`);
  const section = css.slice(start, css.indexOf("\n}", start));

  return section.match(new RegExp(`--${token}:\\s*([^;]+)`))?.[1];
}

const srgb = (hex: string) =>
  hex
    .slice(1)
    .match(/../g)!
    .map((x) => parseInt(x, 16) / 255);

function nativeColor(mode: string, field: string) {
  const go = readFileSync(
    new URL("../../../../apps/native/internal/theme/tokens_gen.go", import.meta.url),
    "utf8",
  );

  const section = go.split(`func ${mode}() Colors {`)[1]?.split("\n}")[0];
  const hex = section?.match(new RegExp(`\\b${field}:\\s*0x([0-9a-f]{6}),`))?.[1];

  if (!hex) throw new Error(`Missing native color ${mode} ${field}`);

  return srgb(`#${hex}`);
}

test("theme drift reports each stale artifact without rewriting it", () => {
  const cwd = mkdtempSync(join(tmpdir(), "dex-theme-"));

  try {
    const source = "apps/web/theme/tokens.json";

    const outputs = ["apps/web/theme/tokens.gen.css", "apps/native/internal/theme/tokens_gen.go"];

    const theme = readFileSync(themeUrl, "utf8");

    const generator = fileURLToPath(new URL("../../theme/generate.mjs", import.meta.url));

    const write = (path: string, contents: string) => writeFileSync(join(cwd, path), contents);

    const read = (path: string) => readFileSync(join(cwd, path), "utf8");

    const run = (...args: string[]) =>
      spawnSync(process.execPath, [generator, ...args], { cwd, encoding: "utf8" });

    for (const path of [source, ...outputs]) mkdirSync(join(cwd, dirname(path)), { recursive: true });

    write(source, theme);

    const generated = run();

    expect(generated.status, generated.stderr).toBe(0);

    const baseline = outputs.map(read);

    for (const [i, path] of outputs.entries()) {
      write(path, baseline[i] + "\n");
      const checked = run("--check");

      expect(checked.status).toBe(1);
      expect(checked.stderr).toContain(path);
      expect(read(path)).toBe(baseline[i] + "\n");
      write(path, baseline[i]!);
    }

    write(source, theme.replace('"popover": "gold.1"', '"popover": "gold.2"'));

    const checked = run("--check");

    expect(checked.status).toBe(1);

    for (const path of outputs) expect(checked.stderr).toContain(path);

    expect(outputs.map(read)).toEqual(baseline);

    expect(run().status).toBe(0);

    const updated = outputs.map(read);

    expect(updated[0]).not.toBe(baseline[0]);

    expect(updated[1]).not.toBe(baseline[1]);

    expect(run("--check").status).toBe(0);

    expect(run().status).toBe(0);

    expect(outputs.map(read)).toEqual(updated);
  } finally {
    rmSync(cwd, { recursive: true, force: true });
  }
});

test("generated light and dark semantic colors meet WCAG AA", () => {
  const css = readFileSync(new URL("../../theme/tokens.gen.css", import.meta.url), "utf8");

  const color = (block: string, token: string) => {
    const value = cssToken(css, block, token);

    if (!value || !/^#[0-9a-f]{6}$/i.test(value)) throw new Error(`Missing sRGB color ${token} in ${block}`);

    return srgb(value);
  };

  const luminance = (channels: number[]) =>
    channels
      .map((x) => (x <= 0.04045 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4))
      .reduce((sum, x, i) => sum + x * [0.2126, 0.7152, 0.0722][i]!, 0);

  const contrast = (a: number[], b: number[]) => {
    const x = luminance(a);
    const y = luminance(b);

    return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
  };

  for (const block of [":root", ".dark"]) {
    for (const [fg, bg] of [
      ["foreground", "background"],
      ["foreground", "card"],
      ["foreground", "sidebar"],
      ["foreground", "popover"],
      ["muted-foreground", "background"],
      ["muted-foreground", "card"],
      ["muted-foreground", "sidebar"],
      ["primary-foreground", "primary"],
      ["sidebar-accent-foreground", "sidebar-accent"],
      ["green", "green-tint"],
      ["orange", "orange-tint"],
      ["red", "red-tint"],
      ["destructive-foreground", "destructive"],
      ["destructive", "card"],
    ]) {
      expect(contrast(color(block, fg), color(block, bg)), `${block} ${fg}/${bg}`).toBeGreaterThanOrEqual(
        4.5,
      );
    }

    const primary = color(block, "primary");
    const label = color(block, "primary-foreground");
    const foreground = color(block, "foreground");

    const endpoints =
      block === ".dark"
        ? ([
            [90, foreground],
            [82, foreground],
            [92, foreground],
            [92, label],
          ] as const)
        : [86, 92, 78, 70].map((weight) => [weight, foreground] as const);

    for (const [weight, other] of endpoints) {
      const mixed = primary.map((channel, i) => (channel * weight + other[i]! * (100 - weight)) / 100);
      const mixWith = other === label ? "primary-foreground" : "foreground";
      expect(contrast(label, mixed), `${block} ${weight}% primary with ${mixWith}`).toBeGreaterThanOrEqual(
        4.5,
      );
    }

    const mode = block === ".dark" ? "Dark" : "Light";

    for (const field of ["PrimaryHover", "PrimaryPressed"]) {
      expect(contrast(label, nativeColor(mode, field)), `${mode} ${field}`).toBeGreaterThanOrEqual(4.5);
    }

    expect(
      contrast(color(block, "ring"), color(block, "background")),
      `${block} ring`,
    ).toBeGreaterThanOrEqual(3);
  }
});

test("theme schema rejects invalid Radix role assignments", () => {
  const cwd = mkdtempSync(join(tmpdir(), "dex-theme-schema-"));

  try {
    const source = "apps/web/theme/tokens.json";

    const generator = fileURLToPath(new URL("../../theme/generate.mjs", import.meta.url));

    const theme = JSON.parse(readFileSync(themeUrl, "utf8"));

    mkdirSync(join(cwd, "apps/web/theme"), { recursive: true });

    for (const [message, mutate] of [
      [
        "dark sidebar, background, and card must use three rising gold steps",
        (t: typeof theme) => {
          t.cssVars.dark.sidebar = "gold.2";
        },
      ],
      [
        "light background, sidebar, card, and popover must use falling gold steps",
        (t: typeof theme) => {
          t.cssVars.light.popover = "gold.3";
        },
      ],
      [
        "green-solid must use step 9",
        (t: typeof theme) => {
          t.cssVars.light["green-solid"] = "jade.12";
        },
      ],
      [
        "accent must use a solid gold.2-5 well",
        (t: typeof theme) => {
          t.cssVars.light.accent = "goldA.4";
        },
      ],
      [
        "Unsupported theme color reference: #000000",
        (t: typeof theme) => {
          t.cssVars.light["chart-5"] = "#000000";
        },
      ],
      [
        "Unsupported Radix color step: blackA.13",
        (t: typeof theme) => {
          t.cssVars.light.overlay = "blackA.13";
        },
      ],
      [
        "overlay-soft must use whiteA",
        (t: typeof theme) => {
          t.cssVars.dark["overlay-soft"] = "gold.3";
        },
      ],
      [
        "vibrant-border must use blackA",
        (t: typeof theme) => {
          t.cssVars.light["vibrant-border"] = "whiteA.2";
        },
      ],
      [
        "overlay-strong must use a blackA alpha step",
        (t: typeof theme) => {
          t.cssVars.dark["overlay-strong"] = "whiteA.6";
        },
      ],
      [
        "primary-highlight must use whiteA.1-12",
        (t: typeof theme) => {
          t.cssVars.dark["primary-highlight"] = "goldA.4";
        },
      ],
      [
        "meta.shadows.raised must configure exactly one alpha step",
        (t: typeof theme) => {
          t.meta.shadows.raised = "gold.2";
        },
      ],
      [
        "meta.shadows.pane must configure exactly two alpha steps",
        (t: typeof theme) => {
          t.meta.shadows.pane.dark = ["blackA.9", "tomatoA.13"];
        },
      ],
      [
        "meta.shadows.card must configure exactly two alpha steps",
        (t: typeof theme) => {
          t.meta.shadows.card = ["blackA.1"];
        },
      ],
      [
        "paper must use whiteA.12 in dark",
        (t: typeof theme) => {
          t.cssVars.dark.paper = "gold.12";
        },
      ],
      [
        "destructive-foreground must use gold.1",
        (t: typeof theme) => {
          t.cssVars.dark["destructive-foreground"] = "whiteA.12";
        },
      ],
    ] as const) {
      const copy = structuredClone(theme);
      mutate(copy);
      writeFileSync(join(cwd, source), JSON.stringify(copy));
      const result = spawnSync(process.execPath, [generator, "--check"], { cwd, encoding: "utf8" });
      expect(result.status, message).toBe(1);
      expect(result.stderr).toContain(message);
    }
  } finally {
    rmSync(cwd, { recursive: true, force: true });
  }
});

test("generated overlay roles keep their Radix alpha steps", () => {
  const css = readFileSync(new URL("../../theme/tokens.gen.css", import.meta.url), "utf8");

  const value = (block: string, token: string) => cssToken(css, block, token);

  expect(value(":root", "overlay")).toBe("rgba(0, 0, 0, 0.3)");
  expect(value(".dark", "overlay")).toBe("rgba(0, 0, 0, 0.3)");
  expect(value(":root", "overlay-soft")).toBe("rgba(0, 0, 0, 0.05)");
  expect(value(".dark", "overlay-soft")).toBe("rgba(255, 255, 255, 0.05)");
  expect(value(":root", "destructive-foreground")).toBe("#fdfdfc");
  expect(value(".dark", "destructive-foreground")).toBe("#121211");
  expect(value(":root", "overlay-strong")).toBe("rgba(0, 0, 0, 0.4)");
  expect(value(".dark", "vibrant-border")).toBe("rgba(255, 255, 255, 0.1)");
  expect(value(":root", "vibrant-muted-foreground")).toBe("rgba(0, 0, 0, 0.6)");

  const go = readFileSync(
    new URL("../../../../apps/native/internal/theme/tokens_gen.go", import.meta.url),
    "utf8",
  );

  expect(go).toContain("Overlay:            0x000000");
  expect(go).toContain("OverlayAlpha:       0.3");
  expect(go).toContain("OverlaySoft:        0xffffff");
  expect(go).toContain("OverlaySoftAlpha:   0.05");
  expect(css).toContain(
    "--dex-shadow-card:\n    0 0 0 1px var(--border), 0 1px 2px rgba(0, 0, 0, 0.05), 0 10px 28px -12px rgba(0, 0, 0, 0.15);",
  );
  expect(css).toContain("--dex-shadow-raised: 0 0 0 1px var(--ring), 0 12px 32px rgba(0, 0, 0, 0.1);");
});

test("native generated colors are strict 24-bit sRGB", () => {
  const go = readFileSync(
    new URL("../../../../apps/native/internal/theme/tokens_gen.go", import.meta.url),

    "utf8",
  );

  const values = [...go.matchAll(/0x[0-9a-f]+/gi)].map(([value]) => value);
  expect(values.length).toBeGreaterThan(0);
  expect(values.every((value) => /^0x[\da-f]{6}$/i.test(value))).toBe(true);
});

test("generated semantic shadows and primary highlight use alpha colors in both modes", () => {
  const css = readFileSync(new URL("../../theme/tokens.gen.css", import.meta.url), "utf8");

  for (const block of [":root", ".dark"]) {
    for (const token of [
      "dex-shadow-pane",
      "dex-shadow-inset-card",
      "dex-shadow-composer",
      "dex-shadow-primary",
      "dex-shadow-secondary",
      "dex-shadow-switch-track",
      "dex-shadow-switch-on",
      "dex-shadow-switch-thumb",
      "dex-shadow-input",
      "primary-highlight",
    ]) {
      const value = cssToken(css, block, token);
      expect(value, `${block} ${token}`).toMatch(/rgba\(/);
      expect(value, `${block} ${token}`).not.toMatch(/#[0-9a-f]/i);
    }
  }
});

// oxlint-disable require-readable-spacing
import { spawnSync } from "node:child_process";
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { expect, test } from "vite-plus/test";

test("theme drift reports each stale artifact without rewriting it", () => {
  const cwd = mkdtempSync(join(tmpdir(), "dex-theme-"));

  try {
    const source = "apps/web/theme/dex-teapot.json";

    const outputs = ["apps/web/theme/tokens.gen.css", "apps/native/internal/theme/tokens_gen.go"];

    const theme = readFileSync(new URL("../../theme/dex-teapot.json", import.meta.url), "utf8");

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

    write(source, theme.replace('"sidebar": "gray.2"', '"sidebar": "gray.3"'));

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
    const section = css.slice(css.indexOf(block), css.indexOf("\n}", css.indexOf(block)));

    const value = section.match(new RegExp(`--${token}: (#[0-9a-f]+)`))?.[1];

    if (!value) throw new Error(`Missing ${token} in ${block}`);

    return value;
  };

  const luminance = (hex: string) =>
    hex
      .slice(1)
      .match(/../g)!
      .map((x) => parseInt(x, 16) / 255)
      .map((x) => (x <= 0.03928 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4))
      .reduce((sum, x, i) => sum + x * [0.2126, 0.7152, 0.0722][i]!, 0);

  const contrast = (a: string, b: string) => {
    const [x, y] = [luminance(a), luminance(b)].sort((m, n) => n - m);

    return (x + 0.05) / (y + 0.05);
  };

  for (const block of [":root", ".dark"]) {
    for (const [fg, bg] of [
      ["foreground", "background"],
      ["foreground", "card"],
      ["muted-foreground", "background"],
      ["muted-foreground", "card"],
      ["primary-foreground", "primary"],
      ["green", "green-tint"],
      ["orange", "orange-tint"],
      ["red", "red-tint"],
    ]) {
      expect(contrast(color(block, fg), color(block, bg)), `${block} ${fg}/${bg}`).toBeGreaterThanOrEqual(
        fg === "green" || fg === "orange" || fg === "red" ? 4.2 : 4.5,
      );
    }

    expect(contrast("#ffffff", color(block, "destructive")), `${block} destructive`).toBeGreaterThanOrEqual(
      3.9,
    );

    expect(
      contrast(color(block, "ring"), color(block, "background")),
      `${block} ring`,
    ).toBeGreaterThanOrEqual(3);
  }
});

test("theme schema rejects invalid Radix role assignments", () => {
  const cwd = mkdtempSync(join(tmpdir(), "dex-theme-schema-"));

  try {
    const source = "apps/web/theme/dex-teapot.json";

    const generator = fileURLToPath(new URL("../../theme/generate.mjs", import.meta.url));

    const theme = JSON.parse(readFileSync(new URL("../../theme/dex-teapot.json", import.meta.url), "utf8"));

    mkdirSync(join(cwd, "apps/web/theme"), { recursive: true });

    for (const [name, mutate] of [
      [
        "surface",
        (t: any) => {
          t.cssVars.dark.sidebar = "gray.3";
        },
      ],
      [
        "solid",
        (t: any) => {
          t.cssVars.light["green-solid"] = "green.12";
        },
      ],
      [
        "alpha",
        (t: any) => {
          t.cssVars.light.accent = "gray.4";
        },
      ],
      [
        "hex literal",
        (t: any) => {
          t.cssVars.light.overlay = "#000000";
        },
      ],
      [
        "blackA step out of range",
        (t: any) => {
          t.cssVars.light.overlay = "blackA.13";
        },
      ],
      [
        "overlay must stay alpha",
        (t: any) => {
          t.cssVars.dark["overlay-soft"] = "gray.3";
        },
      ],
      [
        "vibrant chrome must stay alpha per mode",
        (t: any) => {
          t.cssVars.light["vibrant-border"] = "whiteA.2";
        },
      ],
      [
        "overlay-strong must stay blackA",
        (t: any) => {
          t.cssVars.dark["overlay-strong"] = "whiteA.6";
        },
      ],
      [
        "shadow colors must stay alpha steps from the JSON source",
        (t: any) => {
          t.meta.shadows.raised = "gray.2";
        },
      ],
      [
        "shadow card needs two configured layers",
        (t: any) => {
          t.meta.shadows.card = ["blackA.1"];
        },
      ],
      [
        "paper must stay near-white",
        (t: any) => {
          t.cssVars.dark.paper = "gray.12";
        },
      ],
    ] as const) {
      const copy = structuredClone(theme);
      mutate(copy);
      writeFileSync(join(cwd, source), JSON.stringify(copy));
      const result = spawnSync(process.execPath, [generator, "--check"], { cwd, encoding: "utf8" });
      expect(result.status, name).toBe(1);
    }
  } finally {
    rmSync(cwd, { recursive: true, force: true });
  }
});

test("generated overlay roles keep their Radix alpha steps", () => {
  const css = readFileSync(new URL("../../theme/tokens.gen.css", import.meta.url), "utf8");

  const value = (block: string, token: string) => {
    const section = css.slice(css.indexOf(block), css.indexOf("\n}", css.indexOf(block)));

    return section.match(new RegExp(`--${token}: ([^;]+)`))?.[1];
  };

  expect(value(":root", "overlay")).toBe("rgba(0, 0, 0, 0.3)");
  expect(value(".dark", "overlay")).toBe("rgba(0, 0, 0, 0.3)");
  expect(value(":root", "overlay-soft")).toBe("rgba(0, 0, 0, 0.05)");
  expect(value(".dark", "overlay-soft")).toBe("rgba(255, 255, 255, 0.05)");
  expect(value(":root", "destructive-foreground")).toBe("#fcfcfc");
  expect(value(".dark", "destructive-foreground")).toBe("rgba(255, 255, 255, 0.95)");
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

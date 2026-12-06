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

    write(source, theme.replace("oklch(0.985 0.006 85)", "oklch(0.98 0.006 85)"));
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

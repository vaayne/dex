import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";
import { buildGenUIPrompt } from "../src/lib/genui/catalog.ts";

const target = "internal/engine/builtin/dex/references/genui.md";
const output = `${buildGenUIPrompt().trim()}\n`;

const check = process.argv.includes("--check");

if (check) {
  let current = "";

  try {
    current = readFileSync(target, "utf8");
  } catch {
    console.error(`genui drift: missing ${target}; run mise run generate genui`);
    process.exit(1);
  }

  if (current !== output) {
    console.error(`genui drift: ${target} is out of date; run mise run generate genui`);
    process.exit(1);
  }
} else {
  mkdirSync(dirname(target), { recursive: true });
  writeFileSync(target, output);
}

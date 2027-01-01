// Run from the repository root. See docs/dev/sessions.md for the two independent test runs.
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { basename, join, resolve } from "node:path";

const base = "03c96be5ded17b669d796ca9b79494c97bbfea1a";
const files = [
  "internal/engine/cli_stdio.go",
  "internal/engine/dex_skill.go",
  "internal/engine/extensions.go",
  "internal/engine/skills.go",
  "internal/session/session_extensions.go",
  "internal/session/session.go",
  "internal/session/cli.go",
  "internal/engine/builtin/dex/references/session.md",
  "internal/engine/builtin/dex/references/extensions.md",
];
const cases = {
  FindsDexGuidanceInNativeModelRequests: 5,
  SeesCLIToolsForEachSessionKind: 5,
  ReadsTheSameReadOnlyDexReferenceOnBothBackends: 5,
  SeesTaskToolsInFirstNativeDeliveryRequest: 1,
  KeepsMainPromptAcrossInputSources: 3,
  RunsProjectMainOnCLI: 1,
  CompactsSession: 1,
  MeasuresProjectPrompt: 6,
  MeasuresDeferredTools: 6,
};

function measure(version, dir) {
  const sources = {};
  const replacements = {};
  for (const file of files) {
    const data = version === "base" ? execFileSync("git", ["show", base + ":" + file]) : readFileSync(file);
    sources[file] = createHash("sha256").update(data).digest("hex");
    if (version === "base") {
      const path = join(dir, basename(file));
      writeFileSync(path, data);
      replacements[resolve(file)] = path;
    }
  }
  const args = ["test", "-count=1", "-timeout=10m", "-json", "-run", "^TestUser(" + Object.keys(cases).join("|") + ")$"];
  if (version === "base") {
    const overlay = join(dir, "overlay.json");
    writeFileSync(overlay, JSON.stringify({ Replace: replacements }));
    args.push("-overlay=" + overlay);
  }
  // Keep the full Go event stream in memory. Export only sizes and fixed test identifiers.
  const result = spawnSync("go", [...args, "./internal/app"], { encoding: "utf8", maxBuffer: 16 << 20 });
  if (result.error) throw result.error;
  const samples = {};
  let oldRule = false;
  for (const line of result.stdout.trim().split("\n")) {
    const { Test, Output = "", Action } = JSON.parse(line);
    if (!Test) continue;
    if (Action === "fail") console.error(version, Test, "failed");
    if (Output.includes("platform forces delegation")) oldRule = true;
    const match = Output.match(/context sample (\{.*\})/);
    if (!match) continue;
    const values = JSON.parse(match[1]);
    const provider = "wire" in values ? "native" : "cli";
    const name = Test.slice("TestUser".length);
    (samples[provider + "," + name] ??= []).push(values);
  }
  validate(samples);
  // The old production rules must fail the current delegation assertions.
  assert.equal(oldRule, version === "base", "unexpected delegation rule");
  assert.equal(result.status, version === "base" ? 1 : 0, "unexpected go test exit");
  return { version, sources, samples };
}

function validate(samples) {
  const counts = {};
  for (const [key, requests] of Object.entries(samples)) {
    const [provider, name] = key.split(",");
    const group = name.split("/")[0];
    counts[group] = (counts[group] ?? 0) + requests.length;
    const required = ["system", "schema", "direct_count", "section.dex-guide"];
    if (provider === "native") required.push("user", "history", "results", "wire");
    if (group === "SeesCLIToolsForEachSessionKind") required.push("available_count", "eligible_count");
    if (provider === "cli" && group === "MeasuresDeferredTools") required.push("search", "result");
    for (const values of requests) {
      for (const field of Object.keys(values)) {
        if (field.startsWith("tokens.") || field.endsWith("_count")) continue;
        assert(Number.isInteger(values["tokens." + field]), key + " missing token estimate for " + field);
      }
      for (const field of required) assert(Number.isInteger(values[field]), key + " missing " + field);
    }
  }
  assert.deepEqual(counts, cases, "incomplete fixture run");
}

function compare(before, after) {
  validate(before.samples);
  validate(after.samples);
  assert.equal(before.version, "base");
  assert.equal(after.version, "candidate");
  for (const path of files) {
    assert(before.sources[path] && after.sources[path] && before.sources[path] !== after.sources[path], path);
  }
  const keys = Object.keys(before.samples).sort();
  assert.deepEqual(keys, Object.keys(after.samples).sort());
  const rows = ["provider,scenario,request,field,base_bytes,candidate_bytes,delta_bytes,base_est_tokens,candidate_est_tokens,base_count,candidate_count"];
  for (const key of keys) {
    const left = before.samples[key], right = after.samples[key];
    assert.equal(left.length, right.length, key);
    for (const [i, a] of left.entries()) {
      const b = right[i];
      assert.notEqual(a["section.dex-guide"], b["section.dex-guide"], "unchanged guide in " + key);
      if (key.includes("MeasuresProjectPrompt") || key.endsWith(",RunsProjectMainOnCLI")) {
        assert(a["section.work-loop"] && !a["section.front-desk"], "unexpected baseline Project role");
        assert(b["section.front-desk"] && !b["section.work-loop"], "missing Project Main role");
      }
      for (const field of Object.keys({ ...a, ...b }).sort()) {
        if (field.startsWith("tokens.")) continue;
        const x = a[field], y = b[field];
        if (!field.startsWith("section.")) assert(Number.isInteger(x) && Number.isInteger(y), field);
        const metrics = field.endsWith("_count")
          ? ["", "", "", "", "", x, y]
          : [x ?? 0, y ?? 0, (y ?? 0) - (x ?? 0), a["tokens." + field] ?? 0, b["tokens." + field] ?? 0, "", ""];
        rows.push([key, i + 1, field, ...metrics].join(","));
      }
    }
  }
  console.log(rows.join("\n"));
}

const [mode, ...inputs] = process.argv.slice(2);
if (mode === "compare") {
  assert.equal(inputs.length, 2, "expected base.json and candidate.json");
  compare(...inputs.map((path) => JSON.parse(readFileSync(path, "utf8"))));
} else {
  assert(mode === "base" || mode === "candidate");
  const dir = mkdtempSync(join(tmpdir(), "dex-samples-"));
  try {
    console.log(JSON.stringify(measure(mode, dir)));
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

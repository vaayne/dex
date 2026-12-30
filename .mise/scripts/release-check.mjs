import { execFileSync } from "node:child_process";
import { appendFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

// A successful job can have missing or skipped steps. Check every required
// step in check.yml. Actions adds the version to each action name.
const setup = ["actions/checkout", "jdx/mise-action"];
const goSetup = [...setup, "actions/cache/restore"];
const goInstall = [...goSetup, "mise run install"];
const race = [...goSetup, "go mod download", "mise run install dexoar"];
const upload = "actions/upload-artifact";
const checks = new Map([
  ["Lint and drift", [
    ...setup,
    "mise run install",
    "prek validate-config prek.toml",
    "dprint check",
    ".mise/scripts/check-testpolicy",
    "bun test ./.mise/scripts/release-check.test.mjs",
    "node --test .mise/scripts/go-affected-packages.test.mjs",
    "mise run generate --check",
    "git diff --check",
  ]],
  ["Web", [...setup, "mise run install web", "mise run check web"]],
  ["Go lint", [...goInstall, "mise run check go lint"]],
  ["Go build and tests", [...goInstall, "go clean -testcache", "mise run check go build-without-integration"]],
  ["Native builds", [...goInstall, "mise run check native"]],
  ["Engine race tests", [...race, ".mise/scripts/check-go-shard ./internal/engine 0 1", upload]],
  ["Session race tests (1)", [...race, ".mise/scripts/check-go-shard ./internal/session 0 2", upload]],
  ["Session race tests (2)", [...race, ".mise/scripts/check-go-shard ./internal/session 1 2", upload]],
  ["App tests (1)", [...goInstall, ".mise/scripts/check-go-shard ./internal/app 0 3", upload]],
  ["App tests (2)", [...goInstall, ".mise/scripts/check-go-shard ./internal/app 1 3", upload]],
  ["App tests (3)", [...goInstall, ".mise/scripts/check-go-shard ./internal/app 2 3", upload]],
]);

function passed(item) {
  return item.status === "completed" && item.conclusion === "success";
}

export function findFullCheck(repo, sha, api) {
  try {
    const workflow = api("workflows/check.yml");
    if (workflow.path !== ".github/workflows/check.yml" || !Number.isSafeInteger(workflow.id)) return null;
    const { workflow_runs: [run] } = api(
      `workflows/${workflow.id}/runs?branch=main&event=push&head_sha=${sha}&per_page=1`,
    );
    if (!run || run.workflow_id !== workflow.id || run.path !== workflow.path ||
        run.repository.full_name !== repo || run.head_repository.full_name !== repo ||
        run.event !== "push" || run.head_branch !== "main" || run.head_sha !== sha ||
        !Number.isSafeInteger(run.id) || !Number.isSafeInteger(run.run_attempt) || !passed(run)) return null;

    const { jobs, total_count } = api(`runs/${run.id}/attempts/${run.run_attempt}/jobs`);
    const remaining = new Map(checks);
    if (total_count !== remaining.size || jobs.length !== total_count) return null;
    for (const job of jobs) {
      if (job.run_id !== run.id || job.run_attempt !== run.run_attempt || job.head_sha !== sha ||
          !passed(job) || !remaining.has(job.name)) return null;
      const required = new Set(remaining.get(job.name).map(command => "Run " + command));
      for (const step of job.steps) {
        if (step.conclusion === "skipped" && ["Trim build cache", "Save build cache"].includes(step.name)) continue;
        if (!passed(step)) return null;
        required.delete(step.name.replace(/^(Run [^ ]+)@v[0-9.]+$/, "$1"));
      }
      if (required.size) return null;
      remaining.delete(job.name);
    }
    return run.id;
  } catch {
    console.warn("Full Check evidence unavailable. Run all release checks.");
    return null;
  }
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) {
  const { GITHUB_REPOSITORY: repo, GITHUB_SHA: sha, GITHUB_OUTPUT, GITHUB_STEP_SUMMARY } = process.env;
  const head = execFileSync("git", ["rev-parse", "HEAD"], { encoding: "utf8" }).trim();
  const id = head === sha && findFullCheck(repo, sha, path =>
    JSON.parse(execFileSync("gh", ["api", `repos/${repo}/actions/${path}`], { timeout: 10000, encoding: "utf8" }))
  );
  const summary = id
    ? `Reuse Full Check https://github.com/${repo}/actions/runs/${id} for ${head}`
    : `No complete main push evidence for ${head}. Run Full Check here.`;
  console.log(summary);
  appendFileSync(GITHUB_STEP_SUMMARY, summary + "\n");
  appendFileSync(GITHUB_OUTPUT, `reuse=${Boolean(id)}\n`);
}

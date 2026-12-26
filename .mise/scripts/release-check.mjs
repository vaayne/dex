import { execFileSync } from "node:child_process";
import { appendFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

// The API can report success even if a job was skipped. Require each shard
// and its check step in the same attempt. Changes to this list fail closed.
const checks = new Map([
  ["Lint and drift", "Run mise run generate --check"],
  ["Web", "Run mise run check web"],
  ["Go lint and tests", "Run mise run check go without-integration"],
  ["Native builds", "Run mise run check native"],
  ["Engine race tests", "Run .mise/scripts/check-go-shard ./internal/engine 0 1"],
  ["Session race tests (1)", "Run .mise/scripts/check-go-shard ./internal/session 0 2"],
  ["Session race tests (2)", "Run .mise/scripts/check-go-shard ./internal/session 1 2"],
  ["App tests (1)", "Run .mise/scripts/check-go-shard ./internal/app 0 3"],
  ["App tests (2)", "Run .mise/scripts/check-go-shard ./internal/app 1 3"],
  ["App tests (3)", "Run .mise/scripts/check-go-shard ./internal/app 2 3"],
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
      if (!job.steps.some(step => step.name === remaining.get(job.name) && passed(step))) return null;
      for (const step of job.steps) {
        if (step.conclusion === "skipped" && ["Trim build cache", "Save build cache"].includes(step.name)) continue;
        if (!passed(step)) return null;
      }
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

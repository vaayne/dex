import { expect, test } from "bun:test";
import { findFullCheck } from "./release-check.mjs";

const workflows = ".github/workflows";
const full = Bun.YAML.parse(await Bun.file(workflows + "/check.yml").text());
const fast = Bun.YAML.parse(await Bun.file(workflows + "/check-fast.yml").text());
const release = Bun.YAML.parse(await Bun.file(workflows + "/release.yml").text());
const repo = "vaayne/dex";
const sha = "a".repeat(40);
const workflow = { id: 42, path: workflows + "/check.yml" };
const success = { status: "completed", conclusion: "success" };
const run = {
  ...success, id: 71, workflow_id: workflow.id, path: workflow.path, run_attempt: 1,
  repository: { full_name: repo }, head_repository: { full_name: repo },
  event: "push", head_branch: "main", head_sha: sha,
};

// Build the API fixture from the actual job names and shard counts.
function fixture() {
  const jobs = Object.values(full.jobs).flatMap(job =>
    (job.strategy?.matrix.shard ?? [null]).map((shard, index, shards) => ({
      ...success, run_id: run.id, run_attempt: 1, head_sha: sha,
      name: job.name.replace("${{ matrix.shard }}", shard),
      steps: job.steps.map(step => ({
        ...success,
        name: step.name ?? "Run " + (step.run ?? step.uses)
          .replace("${{ strategy.job-index }}", index)
          .replace("${{ strategy.job-total }}", shards.length),
      })),
    }))
  );
  return {
    ["workflows/check.yml"]: workflow,
    ["workflows/42/runs?branch=main&event=push&head_sha=" + sha + "&per_page=1"]: { workflow_runs: [structuredClone(run)] },
    ["runs/71/attempts/1/jobs"]: { total_count: jobs.length, jobs },
  };
}

function lookup(change) {
  const data = fixture();
  const [, runs, page] = Object.values(data);
  change?.(runs.workflow_runs[0], page);
  return findFullCheck(repo, sha, path => structuredClone(data[path]));
}

test("main pushes get separate groups and PRs cannot skip Go on a cache hit", () => {
  for (const workflow of [fast, full]) {
    expect(workflow.concurrency.group).toContain("github.event_name == 'push' && github.run_id");
  }
  const go = fast.jobs.go.steps;
  const seed = go.find(step => step.id === "seed");
  expect(seed.if).toContain("github.event_name == 'push'");
  expect(go.at(-1).if).toBe("steps.paths.outputs.go == 'true' && steps.seed.outputs.cache-hit != 'true'");
});

test("only a complete main push for this workflow and commit can replace release checks", () => {
  expect(full.on.push.branches).toEqual(["main"]);
  expect(lookup()).toBe(71);
  expect(lookup((_, page) => {
    for (const job of page.jobs) {
      for (const step of job.steps) {
        if (["Trim build cache", "Save build cache"].includes(step.name)) step.conclusion = "skipped";
      }
    }
  })).toBe(71);
  for (const patch of [
    { event: "pull_request" }, { event: "workflow_dispatch" }, { head_branch: "topic" },
    { head_sha: "b".repeat(40) }, { workflow_id: 99 }, { path: "other.yml" },
    { repository: { full_name: "other/dex" } }, { head_repository: { full_name: "other/dex" } },
    { status: "in_progress" }, { conclusion: "failure" }, { conclusion: "cancelled" },
    { conclusion: "skipped" }, { run_attempt: 2 },
  ]) {
    expect(lookup(r => Object.assign(r, patch))).toBeNull();
  }
  expect(findFullCheck(repo, sha, () => { throw Error("offline"); })).toBeNull();
  expect(findFullCheck(repo, sha, () => ({}))).toBeNull();
});

test("release rejects a truncated lint job", () => {
  expect(lookup((_, page) => page.jobs[0].steps.pop())).toBeNull();
});

test("release rejects missing checks even when the job reports success", () => {
  const { jobs } = fixture()["runs/71/attempts/1/jobs"];
  for (const [index, job] of jobs.entries()) {
    for (const step of job.steps) {
      if (["Trim build cache", "Save build cache"].includes(step.name)) continue;
      const result = lookup((_, page) => {
        const target = page.jobs[index];
        target.steps = target.steps.filter(s => s.name !== step.name);
      });
      expect(result, job.name + " without " + step.name).toBeNull();
    }
  }
});

test("missing, duplicate, failed or skipped work forces a fresh check", () => {
  for (const change of [
    p => p.jobs.pop(),
    p => { p.jobs.pop(); p.total_count--; },
    p => p.jobs[0].steps = p.jobs[0].steps.slice(0, 2),
    p => p.jobs[0] = p.jobs[1],
    p => p.jobs[0].conclusion = "failure",
    p => p.jobs[0].conclusion = "skipped",
    p => p.jobs[0].steps = [],
    p => p.jobs[0].steps[0].conclusion = "skipped",
    p => p.jobs[0].steps[0].conclusion = "failure",
    p => p.jobs[0].run_attempt++,
  ]) {
    expect(lookup((_, p) => change(p))).toBeNull();
  }
});

// Evaluate the release conditions with Actions' implicit success() for skipped ancestors.
// The expressions here use only comparisons, boolean operators, contains and cancelled.
function simulate({ tag = "v1.0.0", reuse = false, mac = false, skip = false, results = {}, cancelled = false }) {
  const jobs = {};
  const blocked = new Set();
  for (const [id, job] of Object.entries(release.jobs)) {
    const deps = [job.needs ?? []].flat();
    const needs = Object.fromEntries(deps.map(dep => [dep, jobs[dep]]));
    const condition = (job.if ?? "true").replace(/needs\.([\w-]+)/g, 'needs["$1"]');
    const implicit = !condition.includes("cancelled()");
    const upstream = deps.some(dep => blocked.has(dep));
    const enabled = !(implicit && upstream) && Function("needs", "contains", "cancelled", "return (" + condition + ")")(
      needs, (s, value) => s.includes(value), () => cancelled,
    );
    const result = enabled ? results[id] ?? "success" : "skipped";
    if (upstream || result !== "success") blocked.add(id);
    const outputs = id === "prepare"
      ? { tag, should_release: String(!skip), mac_only: String(mac), reuse: String(reuse) }
      : { app_ready: String(result === "success") };
    jobs[id] = { result, outputs };
  }
  return Object.keys(jobs).filter(id => jobs[id].result === "success" &&
    ["check", "publish-stable", "publish-candidate", "candidate-android", "add-mac"].includes(id));
}

test("stable and candidate publication survive only the intended skip", () => {
  for (const tag of ["v1.0.0", "v1.0.0-rc.1"]) {
    const publish = tag.includes("-") ? ["publish-candidate", "candidate-android"] : ["publish-stable"];
    expect(simulate({ tag, reuse: true })).toEqual([...publish, "add-mac"]);
    expect(simulate({ tag })).toEqual(["check", ...publish, "add-mac"]);
    for (const result of ["failure", "skipped", "cancelled"]) {
      expect(simulate({ tag, results: { check: result } })).toEqual([]);
    }
    expect(simulate({ tag, skip: true })).toEqual([]);
    expect(simulate({ tag, reuse: true, results: { "mac-app": "failure" } })).toEqual(publish);
    expect(simulate({ tag, reuse: true, cancelled: true })).toEqual([]);
    for (const id of ["prepare", "server", "smoke-linux", publish[0]]) {
      expect(simulate({ tag, reuse: true, results: { [id]: "failure" } })).toEqual([]);
    }
    expect(simulate({ tag, reuse: true, results: { "android-app": "failure" } }))
      .toEqual(tag.includes("-") ? ["publish-candidate", "add-mac"] : []);
  }
  expect(simulate({ mac: true })).toEqual(["add-mac"]);
});

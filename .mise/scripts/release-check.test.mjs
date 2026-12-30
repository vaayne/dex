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
  const parts = fast.jobs["go-parts"];
  expect(parts.strategy.matrix.mode).toEqual(["lint", "build-changed"]);
  expect(fast.jobs.go.needs).toBe("go-parts");
  expect(fast.jobs.go.steps[0].run).toContain('test "${{ needs.go-parts.result }}" = success');
  const go = parts.steps;
  const seed = go.find(step => step.id === "seed");
  expect(seed.with.key).toContain("matrix.mode");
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
      : {};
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
    for (const id of ["mac-app", "smoke-darwin"]) {
      expect(simulate({ tag, reuse: true, results: { [id]: "failure" } })).toEqual([...publish, "add-mac"]);
    }
    expect(simulate({ tag, reuse: true, results: { "mac-app": "failure", "smoke-darwin": "failure" } })).toEqual(publish);
    expect(simulate({ tag, reuse: true, cancelled: true })).toEqual([]);
    for (const id of ["prepare", "server-build", "server", "smoke-linux", publish[0]]) {
      expect(simulate({ tag, reuse: true, results: { [id]: "failure" } })).toEqual([]);
    }
    expect(simulate({ tag, reuse: true, results: { "android-app": "failure" } }))
      .toEqual(tag.includes("-") ? ["publish-candidate", "add-mac"] : []);
  }
  expect(simulate({ mac: true, results: { server: "failure" } })).toEqual([]);
  expect(simulate({ mac: true })).toEqual(["add-mac"]);
});

const apple = Bun.YAML.parse(await Bun.file(workflows + "/apple-client.yml").text());
const nightly = Bun.YAML.parse(await Bun.file(workflows + "/nightly.yml").text());
const mini = ["self-hosted", "macOS", "ARM64", "dex-release"];
const hosted = ["macos-26"];

function stepScript(step) {
  return `GITHUB_OUTPUT=$(mktemp)
trap 'rm -f "$GITHUB_OUTPUT"' EXIT
${step.run}
cat "$GITHUB_OUTPUT"`;
}

test("Apple client and Nightly select the Mini only for trusted runs", () => {
  for (const entry of [apple.on.workflow_dispatch, apple.on.workflow_call, nightly.on.workflow_dispatch]) {
    expect(entry.inputs.self_hosted_mac.default).toBe(true);
  }
  expect(nightly.jobs.apple.with.self_hosted_mac).toBe("${{ github.event_name == 'schedule' || inputs.self_hosted_mac }}");
  const route = apple.jobs.prepare.steps[0];
  expect(apple.jobs.apple["runs-on"]).toBe("${{ fromJSON(needs.prepare.outputs.mac_runner) }}");
  for (const [event, ref, enabled, runner] of [
    ["schedule", "heads/main", true, mini], ["workflow_dispatch", "heads/main", true, mini],
    ["workflow_dispatch", "heads/release/v1", true, mini], ["workflow_dispatch", "heads/main", false, hosted],
    ["workflow_dispatch", "heads/topic", true, hosted], ["workflow_dispatch", "tags/topic", true, hosted],
    ["pull_request", "pull/1/merge", true, hosted], ["pull_request_target", "heads/main", true, hosted],
  ]) {
    const result = Bun.spawnSync(["bash", "-e", "-c", stepScript(route)], { env: {
      GITHUB_REPOSITORY: repo, GITHUB_EVENT_NAME: event, GITHUB_REF: "refs/" + ref,
      SELF_HOSTED_MAC: String(enabled),
    } });
    expect(result.stdout.toString().trim()).toBe("mac_runner=" + JSON.stringify(runner));
  }
});

test("Release defaults to the Mini without requesting a Mac resume", async () => {
  const inputs = release.on.workflow_dispatch.inputs;
  expect(inputs.self_hosted_mac.default).toBe(true);
  expect(inputs.resume_mac.default).toBe(false);
  const resolve = release.jobs.prepare.steps.find(step => step.id === "resolve");
  const { mkdtempSync, rmSync, copyFileSync, mkdirSync, writeFileSync } = await import("node:fs");
  const cwd = mkdtempSync("/tmp/dex-mac-");
  try {
    mkdirSync(cwd + "/.mise/scripts", { recursive: true });
    for (const script of ["release-notes", "release-mac-assets", "release-updates"]) {
      copyFileSync(".mise/scripts/" + script, cwd + "/.mise/scripts/" + script);
    }
    // Serve legacy XML release assets at the GitHub CLI boundary.
    writeFileSync(cwd + "/go.mod", "  github.com/nsgo-dev/nsgo v0.6.0\n");
    writeFileSync(cwd + "/gh", `#!/bin/bash
case "$1" in
  api) echo '{"assets":[{"name":"appcast-macos_arm64.xml","state":"uploaded"}]}' ;;
  release) echo "/download/$3/" > "$7"
           if [[ $COMPLETE == true ]]; then echo dex-agent_1_darwin_arm64.tar.gz >> "$7"; fi ;;
  *) exit 1 ;;
esac
`, { mode: 0o755 });
    writeFileSync(cwd + "/VERSION", "1.0.0\n");
    writeFileSync(cwd + "/CHANGELOG.md", "## [v1.0.0]\nNotes\n");
    function git(...args) {
      const result = Bun.spawnSync(["git", ...args], { cwd });
      expect(result.exitCode).toBe(0);
      return result.stdout.toString().trim();
    }
    git("init", "-q");
    git("add", ".");
    git("-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-qm", "release");
    git("update-ref", "refs/remotes/origin/main", "HEAD");
    const sha = git("rev-parse", "HEAD");
    function run(env = {}, error = "") {
      const result = Bun.spawnSync(["bash", "-eo", "pipefail", "-c", stepScript(resolve)], { cwd, env: {
        PATH: cwd + ':' + process.env.PATH, GITHUB_REPOSITORY: repo, GITHUB_EVENT_NAME: "workflow_dispatch",
        GITHUB_REF: "refs/heads/release/v1.0.0", GITHUB_REF_TYPE: "branch",
        SELF_HOSTED_MAC: "true", RESUME_MAC: "false", ...env,
      } });
      expect(result.exitCode, result.stderr.toString()).toBe(error ? 1 : 0);
      expect(result.stderr.toString()).toContain(error);
      return result.stdout.toString();
    }
    expect(run()).toContain(JSON.stringify(mini));
    expect(run({ EXPECTED_SHA: sha })).toContain(JSON.stringify(mini));
    expect(run({ SELF_HOSTED_MAC: "false" })).toContain(JSON.stringify(hosted));
    run({ EXPECTED_SHA: "bad" }, "branch moved");
    run({ GITHUB_REF: "refs/heads/topic" }, "trusted release");
    run({ INPUT_TAG: "v1.0.0" }, "trusted release");
    run({ RESUME_MAC: "true" }, "does not exist");
    git("tag", "v1.0.0");
    expect(run()).toContain("should_release=false");
    expect(run({ EXPECTED_SHA: sha })).toContain("mac_only=false");
    expect(run({ RESUME_MAC: "true" })).toContain("mac_only=true");
    run({ RESUME_MAC: "true", COMPLETE: "true" }, "already published");
    const push = { GITHUB_EVENT_NAME: "push", GITHUB_REF_TYPE: "tag", GITHUB_REF: "refs/tags/v1.0.0",
      GITHUB_REF_NAME: "v1.0.0", SELF_HOSTED_MAC: "" };
    expect(run(push)).toContain(JSON.stringify(mini));
    writeFileSync(cwd + "/changed", "different");
    git("add", ".");
    git("-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-qm", "other");
    expect(run(push)).toContain(JSON.stringify(hosted));
    git("update-ref", "refs/remotes/origin/release/v1.0.0", "HEAD");
    expect(run(push)).toContain(JSON.stringify(mini));
    run({ RESUME_MAC: "true" }, "changes release inputs");
  } finally {
    rmSync(cwd, { recursive: true, force: true });
  }
});

test("the Mac app can start before the server and the smoke test uses the selected Mac", () => {
  expect(release.jobs["mac-app"].needs).toBe("prepare");
  const smoke = release.jobs["smoke-darwin"];
  expect(smoke.needs).toEqual(["prepare", "server"]);
  expect(smoke["runs-on"]).toBe("${{ fromJSON(needs.prepare.outputs.mac_runner) }}");
  expect(smoke.permissions).toEqual({ actions: "read" });
  const steps = release.jobs["add-mac"].steps;
  expect(steps.at(-2).if).toContain("needs.mac-app.result == 'success'");
  expect(steps.at(-1).if).toContain("needs.smoke-darwin.result == 'success'");
});

test("server merge checks both archive digests for every target", async () => {
  const { mkdtempSync, rmSync, mkdirSync, writeFileSync, readFileSync } = await import("node:fs");
  const targets = release.jobs["server-build"].strategy.matrix.target;
  expect(targets).toEqual(["linux_amd64", "linux_arm64", "darwin_amd64", "darwin_arm64"]);
  const root = mkdtempSync("/tmp/dex-merge-");
  try {
    for (const target of targets) {
      const dir = root + "/build-" + target;
      mkdirSync(dir);
      const lines = ["dex", "dex-agent"].map(binary => {
        const name = binary + "_v1.0.0_" + target + ".tar.gz";
        writeFileSync(dir + "/" + name, name);
        return new Bun.CryptoHasher("sha256").update(name).digest("hex") + "  " + name;
      });
      writeFileSync(dir + "/" + target + ".sha256", lines.join("\n") + "\n");
    }
    const merge = out => Bun.spawnSync(["bash", ".mise/scripts/release-server-merge", root, root + out, "v1.0.0"]);
    const file = root + "/build-linux_amd64/dex_v1.0.0_linux_amd64.tar.gz";
    writeFileSync(file, "corrupt");
    expect(merge("/bad").exitCode).not.toBe(0);
    writeFileSync(file, "dex_v1.0.0_linux_amd64.tar.gz");
    const result = merge("/dist");
    expect(result.exitCode, result.stderr.toString()).toBe(0);
    expect(readFileSync(root + "/dist/checksums.txt", "utf8").trim().split("\n")).toHaveLength(8);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

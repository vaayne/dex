import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { releaseStable } from "./release-stable.mjs";

const repo = { full_name: "vaayne/dex" };
const sameDayPrevious = "v26.1202.9";
const sameDayTag = "v26.1202.10";
const main = "refs/heads/main";
const initialNotes = "### Upgrade notes\n\n- Back up the data directory.";
const publicRelease = (tag, id) => ({
  id, tag_name: tag, draft: false, prerelease: false, published_at: "2026-12-02T00:00:00Z",
  html_url: "https://github.com/vaayne/dex/releases/tag/" + tag,
});

function scenario(t, { notes = initialNotes, changed = true, newTag = sameDayTag, oldTag = sameDayPrevious } = {}) {
  const prep = "refs/heads/release-prep/" + newTag;
  const branch = "release/" + newTag;
  const releaseRef = "refs/heads/" + branch;
  const cwd = mkdtempSync(join(tmpdir(), "dex-release-stable-"));
  t.after(() => rmSync(cwd, { force: true, recursive: true }));
  const exec = (command, args, extra) => execFileSync(command, args, {
    cwd, env: { ...process.env, ...extra }, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"],
  }).trim();
  const git = (...args) => exec("git", args);
  git("init", "-q");
  git("config", "core.hooksPath", join(cwd, "no-hooks"));
  git("config", "user.name", "Offline test");
  git("config", "user.email", "test@example.invalid");
  writeFileSync(join(cwd, "app"), "previous\n");
  writeFileSync(join(cwd, "VERSION"), oldTag.slice(1) + "\n");
  writeFileSync(join(cwd, "CHANGELOG.md"),
    `# Changelog\n\n## [Unreleased]\n\n## [${oldTag}] - 2026-12-02\n\n- Previous release.\n\n[Unreleased]: https://github.com/vaayne/dex/compare/${oldTag}...HEAD\n`);
  git("add", ".");
  git("commit", "-qm", "Previous release");
  const previous = git("rev-parse", "HEAD");
  if (changed) writeFileSync(join(cwd, "app"), "updated\n");
  const changelog = join(cwd, "CHANGELOG.md");
  writeFileSync(changelog, readFileSync(changelog, "utf8").replace("## [Unreleased]\n", `## [Unreleased]\n\n${notes}\n`));
  git("add", ".");
  git("commit", "-qm", "Update on main");
  const source = git("rev-parse", "HEAD");
  const refs = new Map([[main, source], ["refs/tags/" + oldTag, previous]]);
  const releases = [publicRelease(oldTag, 1),
    { tag_name: "v26.1202.90", draft: true },
    { tag_name: "v26.1202.99-rc.1", prerelease: true, published_at: "2026-12-02T00:00:00Z" },
  ];
  const log = [];
  const writes = [];
  const state = { checks: true, checkBelongs: true, policy: true, advance: false, mergeRace: false, mac: true, dispatchError: false, childFails: false };
  const closed = [];
  let pr;
  let child;
  const archives = (tag) => ["linux_amd64", "linux_arm64", "darwin_arm64", "darwin_amd64"].flatMap((target) =>
    ["dex", "dex-agent"].map((binary) => `${binary}_${tag}_${target}.tar.gz`));
  const run = (command, args, extra = {}) => {
    if (command === "git") {
      if (args[0] === "ls-remote") return [...refs].filter(([key]) => args.slice(2).some((pattern) =>
        pattern.endsWith("*") ? key.startsWith(pattern.slice(0, -1)) : key === pattern))
        .map(([key, sha]) => `${sha}\t${key}`).join("\n");
      if (args[0] === "fetch") return "";
      if (args.includes("push")) {
        assert.equal(extra.GH_TOKEN, "write");
        const [sha, key] = args.at(-1).split(":");
        assert.equal(refs.has(key), false);
        refs.set(key, sha);
        writes.push("prep");
        return "";
      }
      return git(...args);
    }
    if (command === "bash") {
      if (args[0].endsWith("release-mac-assets")) return state.mac ? "false" : "true";
      return exec("bash", [new URL("../tasks/release/bump", import.meta.url).pathname, ...args.slice(1)], extra);
    }
    assert.equal(command, "gh");
    if (args[0] === "release") return archives(args[2]).filter((name) => name !== state.missingChecksum).map((name) => "a".repeat(64) + "  " + name).join("\n");
    const path = args.at(-1).replace(/^repos\/vaayne\/dex\//, "");
    const fields = Object.fromEntries(args.flatMap((arg, i) => arg === "-f" ? [args[i + 1].split(/=(.*)/s, 2)] : []));
    const paginate = (items) => JSON.stringify([items]);
    if (path === "actions/workflows/release.yml") return JSON.stringify({ id: 11 });
    if (path === "releases/latest") return JSON.stringify(releases.findLast((release) => !release.draft && !release.prerelease && release.published_at));
    if (path.startsWith("releases?")) return paginate(releases.filter((item) => !item.draft || extra.GH_TOKEN === "write"));
    if (/^releases\/\d+\/assets\?/.test(path)) {
      const tag = releases.find((item) => item.id === Number(path.split("/")[1])).tag_name;
      const apk = `dex-${tag.slice(1)}-android-arm64.apk`;
      const dmg = `dex-${tag.slice(1)}-macos-arm64.dmg`;
      return paginate([...archives(tag), "checksums.txt", apk, apk + ".sha256", dmg, dmg + ".sha256",
        "appcast-android_arm64.xml", "appcast-macos_arm64.xml"].filter((name) => name !== state.missingAsset).map((name) => ({ name, state: "uploaded", size: 1 })));
    }
    if (path.startsWith("pulls?")) return paginate(pr ? [pr, ...closed] : closed);
    if (path === "pulls") {
      assert.equal(extra.GH_TOKEN, "write");
      pr = { number: 12, state: "open", user: { login: "release-test[bot]", type: "Bot" },
        html_url: "https://github.com/vaayne/dex/pull/12",
        head: { sha: refs.get(prep), ref: fields.head, repo }, base: { ref: "main", repo } };
      writes.push("pr");
      return JSON.stringify(pr);
    }
    if (/^actions\/workflows\/(check-fast|pr-policy).yml\/runs\?/.test(path)) {
      if (state.advance) refs.set(main, previous);
      const isPolicy = path.includes("pr-policy");
      const checkRun = { id: isPolicy ? 15 : 14, head_sha: pr.head.sha, run_attempt: 1, status: "completed",
        conclusion: isPolicy ? "skipped" : state.checks ? "success" : "failure", html_url: "https://github.com/vaayne/dex/actions/runs/14",
        pull_requests: [{ number: state.checkBelongs ? 12 : 23 }] };
      return paginate([{ workflow_runs: [checkRun] }]);
    }
    if (path === "actions/runs/15/attempts/1/jobs") return JSON.stringify({
      jobs: state.policy ? [{ name: "PR policy", conclusion: "skipped" }] : [],
    });
    if (path === "pulls/12/merge") {
      assert.equal(extra.GH_TOKEN, "write");
      assert.deepEqual(fields, { sha: pr.head.sha, merge_method: "squash" });
      const parent = state.mergeRace ? previous : git("rev-parse", pr.head.sha + "^");
      let mergedTree = pr.head.sha + "^{tree}";
      if (state.changedMergeTree) {
        writeFileSync(join(cwd, "app"), "concurrent change\n");
        git("add", "app");
        mergedTree = git("write-tree");
      }
      const sha = git("commit-tree", mergedTree, "-p", parent, "-m", "Squash prep");
      Object.assign(pr, { merged_at: "now", state: "closed", merge_commit_sha: sha });
      refs.set(main, sha);
      writes.push("merge");
      return JSON.stringify({ merged: true, sha });
    }
    if (path === "git/refs") {
      assert.equal(extra.GH_TOKEN, "write");
      assert.deepEqual(fields, { ref: releaseRef, sha: pr.merge_commit_sha });
      refs.set(fields.ref, fields.sha);
      writes.push("freeze");
      return "{}";
    }
    if (path === "actions/workflows/release.yml/dispatches") {
      assert.equal(extra.GH_TOKEN, undefined);
      assert.deepEqual(fields, {
        ref: branch, "inputs[expected_sha]": pr.merge_commit_sha, "inputs[self_hosted_mac]": state.macRunner ?? "true",
      });
      writes.push("dispatch");
      if (state.dispatchError) throw new Error("dispatch response lost");
      child = { id: 16, workflow_id: 11, event: "workflow_dispatch", head_branch: branch,
        head_sha: pr.merge_commit_sha, repository: repo, status: "completed", conclusion: "success" };
      return JSON.stringify({ workflow_run_id: child.id });
    }
    if (path.startsWith("actions/workflows/release.yml/runs?")) {
      return paginate([{ workflow_runs: path.includes("status=") || !child ? [] : [child] }]);
    }
    if (path === "actions/runs/16") {
      child.conclusion = state.childFails ? "failure" : "success";
      if (!state.childFails && !refs.has("refs/tags/" + newTag)) {
        releases.push(publicRelease(newTag, 2));
        refs.set("refs/tags/" + newTag, pr.merge_commit_sha);
      }
      return JSON.stringify(child);
    }
    assert.fail("Unexpected external request " + path);
  };
  return {
    refs, writes, state, log, source,
    retirePR() {
      closed.push({ ...pr, number: 9, state: "closed", merged_at: null });
      pr = undefined;
      refs.delete(prep);
      git("checkout", "--detach", "-q", refs.get(main));
      git("commit", "--allow-empty", "-qm", "Advance main");
      refs.set(main, git("rev-parse", "HEAD"));
    },
    addDraft: (tag) => releases.push({ tag_name: tag, draft: true }),
    async start(now = new Date("2026-12-02T22:00:00Z")) {
      git("checkout", "--detach", "-q", refs.get(main));
      await releaseStable({ now, run,
        pause: async () => { if (!state.checkBelongs) throw new Error("Waiting for the PR's own checks."); },
        report: (message) => log.push(message),
        env: { SELF_HOSTED_MAC: state.macRunner, GITHUB_REPOSITORY: repo.full_name, GITHUB_REF: main, GITHUB_EVENT_NAME: "workflow_dispatch",
          GITHUB_SHA: refs.get(main), GH_TOKEN: "read-dispatch", RELEASE_APP_TOKEN: "write", RELEASE_APP_SLUG: "release-test" },
      });
    },
    read: (path) => readFileSync(join(cwd, path), "utf8"),
  };
}

test("User selects GitHub-hosted macOS for the pinned stable release", async (t) => {
  const release = scenario(t);
  release.state.macRunner = "false";
  await release.start();
  assert.equal(release.writes.at(-1), "dispatch");
});

test("User publishes the next official version from main with the maintained notes", async (t) => {
  const release = scenario(t);
  await release.start();
  assert.deepEqual(release.writes, ["prep", "pr", "merge", "freeze", "dispatch"]);
  assert.equal(release.refs.get(main), release.refs.get("refs/heads/release/" + sameDayTag));
  assert.equal(release.read("VERSION"), "26.1202.10\n");
  assert.ok(release.read("CHANGELOG.md").includes(`## [${sameDayTag}] - 2026-12-02\n\n${initialNotes}`));
  assert.ok(release.read("CHANGELOG.md").includes(`[Unreleased]: https://github.com/vaayne/dex/compare/${sameDayTag}...HEAD`));
  assert.match(release.log.at(-1), /Verified .*v26.1202.10/);
});

test("User must add release notes before any write", async (t) => {
  const release = scenario(t, { notes: "### Changed\n\n<!-- Add entries here. -->\n\n-" });
  const changelog = release.read("CHANGELOG.md");
  await assert.rejects(release.start(), /Add release notes/);
  assert.equal(release.read("CHANGELOG.md"), changelog);
  assert.deepEqual(release.writes, []);
});

test("User cannot publish metadata-only changes", async (t) => {
  const release = scenario(t, { changed: false });
  await assert.rejects(release.start(), /No changes since the latest release/);
  assert.deepEqual(release.writes, []);
});

test("User retries the same PR and version after a failed Check, even the next day", async (t) => {
  const release = scenario(t);
  release.state.checks = false;
  await assert.rejects(release.start(), /Check did not pass/);
  release.state.checks = true;
  await release.start(new Date("2026-12-03T02:00:00Z"));
  assert.deepEqual(release.writes, ["prep", "pr", "merge", "freeze", "dispatch"]);
});

test("User cannot merge with Check on another PR or a missing policy job", async (t) => {
  const release = scenario(t);
  release.state.checkBelongs = false;
  await assert.rejects(release.start(), /Waiting for the PR's own checks/);
  release.state.checkBelongs = true;
  release.state.policy = false;
  await assert.rejects(release.start(), /PR policy did not pass/);
  assert.deepEqual(release.writes, ["prep", "pr"]);
});

test("User cannot release if main moves while checks run", async (t) => {
  const release = scenario(t);
  release.state.advance = true;
  await assert.rejects(release.start(), /main moved/);
  assert.deepEqual(release.writes, ["prep", "pr"]);
});

test("User gets a safe stop if main moves during the squash request", async (t) => {
  const release = scenario(t);
  release.state.mergeRace = true;
  await assert.rejects(release.start(), /unexpected parent or tree/);
  assert.deepEqual(release.writes, ["prep", "pr", "merge"]);
  await assert.rejects(release.start(), /unexpected parent or tree/);
  assert.deepEqual(release.writes, ["prep", "pr", "merge"]);
});

test("User inspects an uncertain dispatch without issuing it twice", async (t) => {
  const release = scenario(t);
  release.state.dispatchError = true;
  await assert.rejects(release.start(), /dispatch response lost/);
  await assert.rejects(release.start(), /without a matching dispatch/);
  assert.deepEqual(release.writes, ["prep", "pr", "merge", "freeze", "dispatch"]);
});

test("User cannot start another release while a published tag lacks Mac assets", async (t) => {
  const release = scenario(t);
  await release.start();
  release.state.mac = false;
  await assert.rejects(release.start(), /Mac recovery procedure. Keep v26.1202.10/);
  assert.deepEqual(release.writes, ["prep", "pr", "merge", "freeze", "dispatch"]);
});

test("User resumes the original Release run after a build failure", async (t) => {
  const release = scenario(t);
  release.state.childFails = true;
  await assert.rejects(release.start(), /inspect .*\/runs\/16 and re-run its failed jobs/i);
  release.state.childFails = false;
  await release.start(new Date("2026-12-03T02:00:00Z"));
  assert.deepEqual(release.writes, ["prep", "pr", "merge", "freeze", "dispatch"]);
  assert.match(release.log.at(-1), /Verified .*v26.1202.10/);
});

const dateChanges = [
  ["v26.1231.9", "v27.101.1", "2027-01-01"],
  ["v27.101.9", "v27.101.10", "2027-01-01"],
  ["v27.109.9", "v27.110.1", "2027-01-10"],
  ["v27.930.9", "v27.1001.1", "2027-10-01"],
  ["v28.228.9", "v28.229.1", "2028-02-29"],
];

for (const [oldTag, newTag, date] of dateChanges) {
  test(`User can publish ${newTag} after ${oldTag} and gets the ISO changelog date`, async (t) => {
    const release = scenario(t, { oldTag, newTag });
    await release.start(new Date(date + "T00:00:00Z"));
    assert.deepEqual(release.writes, ["prep", "pr", "merge", "freeze", "dispatch"]);
    assert.equal(release.read("VERSION"), newTag.slice(1) + "\n");
    assert.ok(release.read("CHANGELOG.md").includes(`## [${newTag}] - ${date}`));
  });
}

test("User retries the first January release on a later UTC day without changing its number", async (t) => {
  const release = scenario(t, { oldTag: "v26.1231.9", newTag: "v27.101.1" });
  release.state.checks = false;
  await assert.rejects(release.start(new Date("2027-01-01T00:00:00Z")), /Check did not pass/);
  release.state.checks = true;
  await release.start(new Date("2027-01-02T00:00:00Z"));
  assert.deepEqual(release.writes, ["prep", "pr", "merge", "freeze", "dispatch"]);
  assert.ok(release.read("CHANGELOG.md").includes("## [v27.101.1] - 2027-01-01"));
});

for (const tag of ["v27.0101.1", "v27.229.1", "v27.431.1", "v27.1301.1", "v27.100.1"]) {
  test(`User cannot reuse the invalid preparation version ${tag}`, async (t) => {
    const release = scenario(t);
    release.refs.set("refs/heads/release-prep/" + tag, release.source);
    const changelog = release.read("CHANGELOG.md");
    await assert.rejects(release.start(new Date("2027-05-01T00:00:00Z")), /Invalid CalVer tag/);
    assert.equal(release.read("VERSION"), "26.1202.9\n");
    assert.equal(release.read("CHANGELOG.md"), changelog);
    assert.deepEqual(release.writes, []);
  });
}

test("User cannot prepare a release when main has a noncanonical date version", async (t) => {
  const release = scenario(t, { oldTag: "v27.0101.1" });
  await assert.rejects(release.start(new Date("2027-01-02T00:00:00Z")), /Invalid CalVer tag/);
  assert.deepEqual(release.writes, []);
});

test("User cannot reuse a September reservation after an October release", async (t) => {
  const release = scenario(t, { oldTag: "v27.1001.1" });
  release.refs.set("refs/heads/release-prep/v27.930.1", release.source);
  await assert.rejects(release.start(new Date("2027-10-02T00:00:00Z")), /v27\.930\.1 must sort after.*v27\.1001\.1/);
  assert.deepEqual(release.writes, []);
});

test("User cannot reuse a reserved tag or release ref", async (t) => {
  const release = scenario(t);
  release.refs.set("refs/heads/release/" + sameDayTag, release.source);
  await assert.rejects(release.start(), /occupied by a branch, tag or release/);
  assert.deepEqual(release.writes, []);
});

test("User cannot allocate a version reserved by a draft with no tag", async (t) => {
  const release = scenario(t);
  release.addDraft(sameDayTag);
  await assert.rejects(release.start(), /occupied by a branch, tag or release/);
  assert.deepEqual(release.writes, []);
});

test("User can rebuild a retired, unmerged preparation on newer main with the same version", async (t) => {
  const release = scenario(t);
  release.state.checks = false;
  await assert.rejects(release.start(), /Check did not pass/);
  release.retirePR();
  release.state.checks = true;
  await release.start();
  assert.deepEqual(release.writes, ["prep", "pr", "prep", "pr", "merge", "freeze", "dispatch"]);
  assert.equal(release.read("VERSION"), "26.1202.10\n");
});

test("User sees a missing Intel Mac archive or its checksum as an incomplete release", async (t) => {
  const release = scenario(t);
  release.state.missingAsset = `dex_${sameDayTag}_darwin_amd64.tar.gz`;
  await assert.rejects(release.start(), /Missing assets: dex_v26\.1202\.10_darwin_amd64\.tar\.gz/);
  release.state.missingAsset = undefined;
  release.state.missingChecksum = `dex-agent_${sameDayTag}_darwin_amd64.tar.gz`;
  await assert.rejects(release.start(), /missing archive checksum entries/);
  assert.deepEqual(release.writes, ["prep", "pr", "merge", "freeze", "dispatch"]);
});

test("User sees that a squash with a changed tree already reserved the version and cannot be retried", async (t) => {
  const release = scenario(t);
  release.state.changedMergeTree = true;
  const message = /Version v26\.1202\.10 was merged to main.*Re-running Release Stable will stop again.*Do not publish that commit.*original preparation head/;
  await assert.rejects(release.start(), message);
  await assert.rejects(release.start(), message);
  assert.deepEqual(release.writes, ["prep", "pr", "merge"]);
});

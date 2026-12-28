import { execFileSync } from "node:child_process";
import { appendFileSync } from "node:fs";
import { pathToFileURL } from "node:url";
import { setTimeout } from "node:timers/promises";

const repository = "vaayne/dex";
const prefix = "release-prep/";
const official = (release) => release && !release.draft && !release.prerelease && release.published_at;

function requireThat(condition, message) {
  if (!condition) throw new Error(message);
}

function parseCalVer(tag) {
  const match = /^v([1-9]\d)\.([1-9]\d{2,3})\.([1-9]\d*)$/.exec(tag);
  if (!match) return null;
  const year = 2000 + Number(match[1]);
  const dayCode = Number(match[2]);
  const month = Math.floor(dayCode / 100);
  const day = dayCode % 100;
  const date = new Date(Date.UTC(year, month - 1, day));
  if (date.getUTCFullYear() !== year || date.getUTCMonth() + 1 !== month || date.getUTCDate() !== day) return null;
  return { year, dayCode, sequence: BigInt(match[3]), isoDate: date.toISOString().slice(0, 10) };
}

export async function releaseStable({
  env = process.env,
  now = new Date(),
  run = (command, args, extra) =>
    execFileSync(command, args, {
      env: { ...env, RELEASE_APP_TOKEN: undefined, ...extra },
      encoding: "utf8",
      maxBuffer: 32 * 1024 * 1024,
      stdio: ["ignore", "pipe", "inherit"],
    }),
  pause = () => setTimeout(15_000),
  report = (message) => {
    console.log(message);
    if (env.GITHUB_STEP_SUMMARY) appendFileSync(env.GITHUB_STEP_SUMMARY, message + "\n\n");
  },
} = {}) {
  const source = env.GITHUB_SHA;
  requireThat(
    env.GITHUB_REPOSITORY === repository && env.GITHUB_REF === "refs/heads/main" &&
      env.GITHUB_EVENT_NAME === "workflow_dispatch" && /^[a-f0-9]{40}$/.test(source),
    "Run Release Stable from vaayne/dex main.",
  );
  requireThat(env.GH_TOKEN && env.RELEASE_APP_TOKEN && env.RELEASE_APP_SLUG, "Set up the stable-release Environment and its GitHub App.");
  const app = env.RELEASE_APP_SLUG + "[bot]";
  const git = (...args) => run("git", args).trim();
  const api = (path, args = [], useApp = false) => {
    const raw = run("gh", ["api", "-H", "X-GitHub-Api-Version: 2026-03-10", ...args, `repos/${repository}/${path}`],
      useApp ? { GH_TOKEN: env.RELEASE_APP_TOKEN } : {});
    return raw ? JSON.parse(raw) : null;
  };
  const pages = (path, useApp) => api(path, ["--paginate", "--slurp"], useApp).flat();
  const post = (path, fields, write, method = "POST") =>
    api(path, ["-X", method, ...Object.entries(fields).flatMap(([key, value]) => ["-f", `${key}=${value}`])], write);
  const remoteRefs = (...refs) => git("ls-remote", "origin", ...refs).split("\n").filter(Boolean)
    .map((line) => line.split("\t"));
  const ref = (name) => remoteRefs(name)[0]?.[0];
  const tagCommit = (tag) => {
    const name = "refs/tags/" + tag;
    const refs = new Map(remoteRefs(name, name + "^{}").map(([sha, key]) => [key, sha]));
    return refs.get(name + "^{}") ?? refs.get(name);
  };
  const main = () => ref("refs/heads/main");
  const assertSource = () => requireThat(main() === source, "main moved. Start a new run from main and inspect any existing preparation PR.");
  const pulls = (branch) => pages(`pulls?state=all&head=${encodeURIComponent("vaayne:" + branch)}&base=main&per_page=100`);
  const fetchObject = (name) => git("fetch", "--no-tags", "origin", name);
  const tree = (sha) => git("rev-parse", sha + "^{tree}");
  const parents = (sha) => git("show", "-s", "--format=%P", sha);
  const waitFor = async (label, query, attempts) => {
    for (let count = 0; count < attempts; count++) {
      const result = query();
      if (result) return result;
      await pause();
    }
    throw new Error(`Timed out waiting for ${label}. Inspect GitHub before retrying.`);
  };

  requireThat(git("rev-parse", "HEAD") === source, "Checkout does not match the workflow event SHA.");
  assertSource();
  const dayCode = (now.getUTCMonth() + 1) * 100 + now.getUTCDate();
  const datePrefix = `v${now.getUTCFullYear() - 2000}.${dayCode}.`;
  const current = "v" + git("show", source + ":VERSION").trim();
  const currentVersion = parseCalVer(current);
  requireThat(currentVersion || /^v0\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/.test(current),
    `Invalid CalVer tag ${current} in main VERSION. Use vYY.MDD.R with a valid UTC date, or a legacy v0.x.y stable version.`);
  // GitHub shows drafts only to callers with push access.
  const releases = pages("releases?per_page=100", true);
  const currentRelease = releases.find((item) => item.tag_name === current);

  const releaseRuns = (query) => pages(`actions/workflows/release.yml/runs?${query}&per_page=100`)
    .flatMap((page) => page.workflow_runs);
  const releaseWorkflow = api("actions/workflows/release.yml");
  const noActiveRelease = () => {
    // All nonterminal states, including runs blocked on approval.
    for (const status of ["queued", "in_progress", "requested", "waiting", "pending"]) {
      const active = releaseRuns("status=" + status);
      requireThat(!active.length, `Release is active: ${active[0]?.html_url}. Inspect it before starting another release.`);
    }
  };

  const checkedPR = (branch, head) => {
    const list = pulls(branch).filter((pr) => pr.state !== "closed" || pr.merged_at !== null);
    requireThat(list.length <= 1, `Multiple PRs for ${branch}. Inspect them before continuing.`);
    const pr = list[0];
    if (pr) {
      requireThat(pr.user.login === app && pr.user.type === "Bot" && pr.head.repo?.full_name === repository &&
        pr.base.repo?.full_name === repository && pr.base.ref === "main" && pr.head.ref === branch &&
        (!head || pr.head.sha === head) && !pr.draft && !pr.auto_merge,
      `Unexpected PR identity or head: ${pr.html_url}.`);
    }
    return pr;
  };

  const verifyMerge = (tag, pr, base, head) => {
    const merge = pr.merge_commit_sha;
    requireThat(pr.merged_at && merge, `Resolve the merge of ${pr.html_url} before continuing.`);
    fetchObject("refs/heads/main");
    git("merge-base", "--is-ancestor", merge, main());
    requireThat(parents(merge) === base && tree(merge) === tree(head),
      `Version ${tag} was merged to main as ${merge} with an unexpected parent or tree. Re-running Release Stable will stop again. Do not publish that commit. Verify original preparation head ${head} (${pr.html_url}) and recover the same version by following docs/dev/releasing.md#recover-a-stable-release.`);
    return merge;
  };

  const complete = (tag, sha, release, requiredLatest) => {
    requireThat(official(release) && tagCommit(tag) === sha, `Expected a public stable release and matching tag for ${tag}.`);
    const version = tag.slice(1);
    const archives = ["linux_amd64", "linux_arm64", "darwin_arm64", "darwin_amd64"]
      .flatMap((target) => ["dex", "dex-agent"].map((binary) => `${binary}_${tag}_${target}.tar.gz`));
    const apps = [`dex-${version}-macos-arm64.dmg`, `dex-${version}-android-arm64.apk`];
    const expected = [...archives, "checksums.txt", ...apps.flatMap((name) => [name, name + ".sha256"]),
      "appcast-android_arm64.xml", "appcast-macos_arm64.xml"];
    const assets = new Set(pages(`releases/${release.id}/assets?per_page=100`)
      .filter((asset) => asset.state === "uploaded" && asset.size > 0).map((asset) => asset.name));
    const missing = expected.filter((name) => !assets.has(name));
    requireThat(!missing.length, `${tag} is incomplete. Missing assets: ${missing.join(", ")}.`);
    const download = (name) => run("gh", ["release", "download", tag, "--repo", repository, "--pattern", name, "--output", "-"]);
    const checksums = download("checksums.txt");
    requireThat(archives.every((name) => checksums.split("\n").some((line) =>
      /^[a-f0-9]{64} [ *]/.test(line) && line.slice(66) === name)), `${tag} is missing archive checksum entries.`);
    requireThat(run("bash", [".mise/scripts/release-mac-assets", "pending"], { RELEASE_TAG: tag }).trim() === "false",
      `${tag} is incomplete. The Mac app feed or update manifest is pending.`);
    if (requiredLatest) requireThat(api("releases/latest").tag_name === tag, `${tag} is not the latest release.`);
    report(`Verified ${release.html_url} at ${sha} with Linux, Android and macOS assets.`);
  };

  let tag = current;
  let merge;
  if (!official(currentRelease)) {
    const pr = currentVersion && checkedPR(prefix + current);
    requireThat(pr?.merged_at, `main VERSION ${current} is unpublished. Finish or recover the manual Release first.`);
    fetchObject(`refs/pull/${pr.number}/head`);
    merge = verifyMerge(tag, pr, parents(pr.head.sha), pr.head.sha);
    report(`Resuming ${pr.html_url} at ${merge}.`);
  } else {
    const previous = tagCommit(current);
    requireThat(previous, `Missing tag for ${current}.`);
    try {
      complete(current, previous, currentRelease, true);
    } catch (error) {
      const currentRuns = releaseRuns(`head_sha=${previous}`);
      const recovery = currentRuns.find((item) => item.head_branch === "release/" + current);
      throw new Error(`${error.message} Inspect ${recovery?.html_url ?? "the original Release run in Actions"}. For missing Mac files, see the Mac recovery procedure. Keep ${current}.`);
    }
    noActiveRelease();
    const pending = remoteRefs(`refs/heads/${prefix}*`).filter(([, name]) =>
      !releases.some((item) => item.tag_name === name.slice(("refs/heads/" + prefix).length) && official(item)));
    requireThat(pending.length <= 1, "Multiple pending preparation branches. Inspect them before continuing.");
    const dayReleases = releases.filter((item) => official(item) && item.tag_name.startsWith(datePrefix));
    const sequence = dayReleases.reduce((max, item) => {
      const number = parseCalVer(item.tag_name)?.sequence ?? 0n;
      return number > max ? number : max;
    }, 0n) + 1n;
    const pendingRef = pending[0]?.[1];
    tag = pendingRef?.slice(("refs/heads/" + prefix).length) ?? datePrefix + sequence;
    const version = parseCalVer(tag);
    requireThat(version, `Invalid CalVer tag ${tag}. Use vYY.MDD.R with a valid UTC date and no leading zeros in the date segment.`);
    requireThat(!tagCommit(tag) && !ref("refs/heads/release/" + tag) && !releases.some((item) => item.tag_name === tag),
      `${tag} is occupied by a branch, tag or release. Inspect it before making another reservation.`);
    requireThat(!currentVersion || version.year > currentVersion.year || (version.year === currentVersion.year &&
      (version.dayCode > currentVersion.dayCode ||
        (version.dayCode === currentVersion.dayCode && version.sequence > currentVersion.sequence))),
    `${tag} must sort after the current CalVer ${current}.`);
    requireThat(git("diff", "--name-only", previous, source, "--", ".", ":!VERSION", ":!CHANGELOG.md"),
      "No changes since the latest release apart from VERSION and CHANGELOG.md.");
    const changelog = git("show", source + ":CHANGELOG.md");
    const [, ...sections] = changelog.split(/^## \[/m);
    const unreleased = sections.filter((section) => /^Unreleased\][^\S\n]*\n/.test(section));
    const body = unreleased[0]?.slice("Unreleased]".length).split(/^\[[^\]]+\]: /m)[0]
      .replace(/<!--[\s\S]*?-->/g, "").split("\n");
    requireThat(unreleased.length === 1 && body.some((line) =>
      !/^\s*(?:#|<!--|`{3}|~{3}|\[.*\]:)/.test(line) && /[\p{L}\p{N}]/u.test(line)),
    "Add release notes under ## [Unreleased] in CHANGELOG.md before running Release Stable.");
    requireThat(/^\[Unreleased\]: /m.test(changelog) && !sections.some((section) => section.startsWith(tag + "]")),
      "Check the Unreleased compare link and remove any duplicate release heading.");

    const branch = prefix + tag;
    const title = `ci: Prepare Dex ${tag}`;
    run("bash", [".mise/tasks/release/bump", "--prepare-only", tag], { RELEASE_DATE: version.isoDate });
    git("add", "--", "VERSION", "CHANGELOG.md");
    const preparedTree = git("write-tree");
    let head = pending[0]?.[0];
    if (head) {
      fetchObject(pendingRef);
      requireThat(parents(head) === source && tree(head) === preparedTree,
        `${pendingRef} was prepared from a different source or has unexpected changes. Inspect it before continuing.`);
    } else {
      git("-c", "user.name=github-actions[bot]", "-c", "user.email=41898282+github-actions[bot]@users.noreply.github.com",
        "commit", "-m", title);
      head = git("rev-parse", "HEAD");
      assertSource();
      run("git", ["-c", "credential.helper=", "-c", "credential.helper=!gh auth git-credential", "push",
        "--force-with-lease=refs/heads/" + branch + ":", "origin", head + ":refs/heads/" + branch],
      { GH_TOKEN: env.RELEASE_APP_TOKEN });
    }
    let pr = checkedPR(branch, head);
    if (!pr) {
      assertSource();
      pr = post("pulls", { title, head: branch, base: "main",
        body: "## What\n\nPrepare the stable VERSION and the dated changelog section.\n\n## Why\n\nSync release metadata to main before publication.\n\n## How\n\nRoll the maintained Unreleased section into this version.\n\n## Test\n\nRelease Stable requires Check and PR policy before merge." }, true);
    }
    requireThat(pr.state === "open", `Inspect closed release PR ${pr.html_url}.`);
    report(`Prepared ${tag} from ${source}: ${pr.html_url} (head ${head}).`);

    await waitFor("Check and PR policy", () => {
      assertSource();
      const live = checkedPR(branch, head);
      requireThat(live?.state === "open" && live.number === pr.number, `Release PR changed: ${pr.html_url}.`);
      const checkRun = (workflow) => pages(
        `actions/workflows/${workflow}/runs?event=pull_request&head_sha=${head}&branch=${encodeURIComponent(branch)}&per_page=100`,
      ).flatMap((page) => page.workflow_runs).find((item) =>
        item.head_sha === head && item.pull_requests?.some((pull) => pull.number === pr.number));
      const check = checkRun("check-fast.yml");
      const policy = checkRun("pr-policy.yml");
      if (check?.status !== "completed" || policy?.status !== "completed") return false;
      requireThat(check.conclusion === "success", `Check did not pass: ${check.html_url}.`);
      const jobs = api(`actions/runs/${policy.id}/attempts/${policy.run_attempt}/jobs`).jobs;
      requireThat(["success", "skipped"].includes(policy.conclusion) && jobs.some((job) => job.name === "PR policy" &&
        ["success", "skipped"].includes(job.conclusion)), `PR policy did not pass: ${policy.html_url}.`);
      report(`Check passed: ${check.html_url}. PR policy: ${policy.html_url}.`);
      return true;
    }, 100);
    assertSource();
    noActiveRelease();
    requireThat(!tagCommit(tag) && !ref("refs/heads/release/" + tag) &&
      !pages("releases?per_page=100", true).some((item) => item.tag_name === tag),
    `${tag} became occupied before merge. Inspect the concurrent release.`);
    assertSource();
    const result = post(`pulls/${pr.number}/merge`, { sha: head, merge_method: "squash" }, true, "PUT");
    requireThat(result.merged, `GitHub rejected the protected squash merge: ${pr.html_url}.`);
    merge = verifyMerge(tag, checkedPR(branch, head), source, head);
    requireThat(merge === result.sha, "The merge response and merged PR disagree.");
  }

  const branch = "release/" + tag;
  const fullRef = "refs/heads/" + branch;
  const original = () => {
    const runs = releaseRuns(`branch=${encodeURIComponent(branch)}&event=workflow_dispatch&head_sha=${merge}`);
    requireThat(runs.length <= 1, `Multiple Release runs for ${branch}. Inspect the run history before continuing.`);
    return runs[0];
  };
  let releaseRun = original();
  const branchSha = ref(fullRef);
  requireThat(branchSha === merge || (!branchSha && !releaseRun), `${branch} is missing or points to a different commit. Inspect the branch.`);
  if (!releaseRun) {
    requireThat(!branchSha && !tagCommit(tag) && !releases.some((item) => item.tag_name === tag),
      `${tag} already has a branch, tag or release without a matching dispatch. Inspect Release history; recover manually before retrying.`);
    noActiveRelease();
    requireThat(main() === merge || (main() === source && current === tag), "main moved after merge. Start again from main.");
    // Creation is the dispatch claim. A pre-existing ref without a run is
    // ambiguous after an interrupted request, so only its creator can dispatch.
    post("git/refs", { ref: fullRef, sha: merge }, true);
    requireThat(ref(fullRef) === merge, "The release branch changed before dispatch.");
    report(`Pinned ${branch} to ${merge}. If dispatch is uncertain, inspect Release runs before dispatching manually.`);
    const dispatch = post("actions/workflows/release.yml/dispatches", {
      ref: branch, "inputs[expected_sha]": merge, "inputs[self_hosted_mac]": env.SELF_HOSTED_MAC ?? "true",
    }, false);
    requireThat(Number.isSafeInteger(dispatch?.workflow_run_id), "Dispatch did not return a run ID. Inspect Release history before retrying.");
    const id = dispatch.workflow_run_id;
    report(`Dispatched https://github.com/${repository}/actions/runs/${id}.`);
    releaseRun = api(`actions/runs/${id}`);
  }
  const id = releaseRun.id;
  const link = `https://github.com/${repository}/actions/runs/${id}`;
  report(`Watching ${link} for ${tag} at ${merge}.`);
  const finished = await waitFor(link, () => {
    const item = api(`actions/runs/${id}`);
    requireThat(item.workflow_id === releaseWorkflow.id && item.event === "workflow_dispatch" &&
      item.head_branch === branch && item.head_sha === merge && item.repository.full_name === repository,
    `Unexpected Release run identity: ${link}.`);
    return item.status === "completed" && item;
  }, 265);
  try {
    requireThat(ref(fullRef) === merge, `${branch} moved during Release.`);
    complete(tag, merge, pages("releases?per_page=100").find((item) => item.tag_name === tag), true);
    requireThat(finished.conclusion === "success", `Release concluded ${finished.conclusion}.`);
  } catch (error) {
    throw new Error(`${error.message} Inspect ${link} and re-run its failed jobs. If only Mac files are pending, see the Mac recovery procedure. Keep ${tag}.`);
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  releaseStable().catch((error) => {
    console.error(error.message);
    process.exitCode = 1;
  });
}

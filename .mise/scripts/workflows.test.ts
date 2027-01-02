import { expect, test } from "bun:test";
const workflows = ".github/workflows";
const full = Bun.YAML.parse(await Bun.file(workflows + "/check.yml").text());
const fast = Bun.YAML.parse(await Bun.file(workflows + "/check-fast.yml").text());
const release = Bun.YAML.parse(await Bun.file(workflows + "/release.yml").text());
const repo = "vaayne/dex";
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
  expect(smoke.needs).toEqual(["prepare", "sign-darwin"]);
  expect(release.jobs["sign-darwin"].needs).toEqual(["prepare", "server"]);
  for (const id of ["mac-app", "sign-darwin"]) {
    expect(release.jobs[id].environment).toBe("apple-macos");
    expect(release.jobs[id]["runs-on"]).toBe("macos-26");
  }
  expect(simulate({ results: { "sign-darwin": "failure", "mac-app": "failure" } }))
    .toEqual(["check", "publish-stable"]);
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

test("iOS distribution limits signing to main and selects stable Xcode 27+ before checks and signing", async () => {
  const workflow = Bun.YAML.parse(await Bun.file(workflows + "/apple-release.yml").text());
  expect(Object.keys(workflow.on).sort()).toEqual(["push", "workflow_dispatch"]);
  expect(workflow.on.push).toEqual({ branches: ["main"], paths: ["VERSION"] });
  expect(workflow.on.workflow_dispatch.inputs.testflight.default).toBe(false);
  const job = workflow.jobs.distribute;
  expect(job.if).toBe("github.repository == 'vaayne/dex' && github.ref == 'refs/heads/main'");
  expect(job.environment).toBe("apple-release");
  expect(job["runs-on"]).toBe("xcode-27");
  const selectIndex = job.steps.findIndex((step) => step.name === "Select stable Xcode 27+");
  const checkIndex = job.steps.findIndex((step) => step.run === "mise run check apple");
  const signIndex = job.steps.findIndex((step) => step.name === "Sign and validate the IPA");
  expect(selectIndex).toBeGreaterThan(-1);
  expect(selectIndex).toBeLessThan(checkIndex);
  expect(checkIndex).toBeLessThan(signIndex);
  expect(job.steps[selectIndex].run).toContain(".mise/scripts/ios-xcode.ts");
  expect(job.steps[selectIndex].run).toContain("DEVELOPER_DIR=$developer_dir");
  expect(job.steps[selectIndex].run).toContain("GITHUB_ENV");
  expect(job.steps[signIndex].env.TESTFLIGHT).toBe("${{ github.event_name == 'push' || inputs.testflight }}");

  const nsgo = Bun.YAML.parse(await Bun.file("apps/native/nsgo.yaml").text());
  expect(nsgo.apple.info.LSMinimumSystemVersion).toBe("14.0");
  expect(nsgo.apple.info.MinimumOSVersion).toBe("17.0");
});

test("ios-xcode selects stable Xcode 27+ with iOS 27+ SDK and guards apple-distribution ios only", async () => {
  const { mkdtempSync, rmSync, mkdirSync, writeFileSync, symlinkSync, realpathSync } = await import("node:fs");
  const dir = mkdtempSync("/tmp/dex-xcode-");
  const bin = dir + "/bin";
  const apps = dir + "/Applications";
  mkdirSync(bin, { recursive: true });
  mkdirSync(apps, { recursive: true });
  try {
    const makeXcode = (name: string, version: string, build: string, sdk: string) => {
      const appPath = `${apps}/${name}`;
      const devDir = `${appPath}/Contents/Developer`;
      const sdkDir = `${devDir}/Platforms/iPhoneOS.platform/Developer/SDKs/iPhoneOS${sdk}.sdk`;
      mkdirSync(sdkDir, { recursive: true });
      writeFileSync(`${devDir}/.meta.json`, JSON.stringify({ version, build, sdk, sdkDir }));
      return { appPath, devDir: realpathSync(devDir) };
    };
    const x266 = makeXcode("Xcode_26.6.app", "26.6", "17F113", "26.5");
    const x270 = makeXcode("Xcode_27.0.app", "27.0", "27A266a", "27.0");
    const x271 = makeXcode("Xcode_27.1.app", "27.1", "27A9275", "27.1");
    const x272 = makeXcode("Xcode_27.2.app", "27.2", "27B52", "27.2");
    const x273rc = makeXcode("Xcode_27.3_Release_Candidate.app", "27.3", "27C46", "27.3");
    const x270oldSdk = makeXcode("Xcode_27.0_OldSDK.app", "27.0", "27A200", "26.5");
    const x273beta = makeXcode("Xcode-beta.app", "27.3 beta 1", "27C10", "27.3");
    symlinkSync(x273rc.appPath, `${apps}/Xcode_27.3.app`);
    symlinkSync(x271.appPath, `${apps}/Xcode.app`);
    const clt = `${dir}/Library/Developer/CommandLineTools`;
    mkdirSync(clt, { recursive: true });

    const command = (name: string, body: string) => writeFileSync(`${bin}/${name}`, body, { mode: 0o755 });
    command("xcode-select", `#!/bin/bash\nif [[ "$1" == "-p" ]]; then echo "\${ACTIVE_DEV_DIR:-}"; else exit 1; fi\n`);
    command("xcodebuild", `#!/usr/bin/env bun
import { readFileSync } from "node:fs";
if (Bun.argv[2] !== "-version") process.exit(1);
const meta = JSON.parse(readFileSync(process.env.DEVELOPER_DIR + "/.meta.json", "utf8"));
console.log("Xcode " + meta.version);
console.log("Build version " + meta.build);
`);
    command("xcrun", `#!/usr/bin/env bun
import { readFileSync } from "node:fs";
const meta = JSON.parse(readFileSync(process.env.DEVELOPER_DIR + "/.meta.json", "utf8"));
if (Bun.argv[2] === "--sdk" && Bun.argv[3] === "iphoneos" && Bun.argv[4] === "--show-sdk-version") console.log(meta.sdk);
else if (Bun.argv[2] === "--sdk" && Bun.argv[3] === "iphoneos" && Bun.argv[4] === "--show-sdk-path") console.log(meta.sdkDir);
else process.exit(1);
`);
    command("security", `#!/bin/bash\necho "SECURITY_CALLED:$*" >&2\nexit 99\n`);

    const runSelect = (env: Record<string, string>, appsDir = apps) => {
      const cleanEnv = { ...process.env, PATH: `${bin}:${process.env.PATH}`, DEX_XCODE_APPS_DIR: appsDir, ...env };
      if (!("DEVELOPER_DIR" in env)) delete cleanEnv.DEVELOPER_DIR;
      return Bun.spawnSync({ cmd: ["bun", ".mise/scripts/ios-xcode.ts"], env: cleanEnv });
    };

    // Active symlink to stable 27.1 is kept.
    let res = runSelect({ ACTIVE_DEV_DIR: `${apps}/Xcode.app/Contents/Developer` });
    expect(res.exitCode, res.stderr.toString()).toBe(0);
    expect(res.stdout.toString().trim()).toBe(x271.devDir);

    // Explicit DEVELOPER_DIR accepts both .app and .app/Contents/Developer.
    res = runSelect({ DEVELOPER_DIR: x272.appPath });
    expect(res.exitCode, res.stderr.toString()).toBe(0);
    expect(res.stdout.toString().trim()).toBe(x272.devDir);
    res = runSelect({ DEVELOPER_DIR: x270.devDir });
    expect(res.exitCode, res.stderr.toString()).toBe(0);
    expect(res.stdout.toString().trim()).toBe(x270.devDir);

    // Active old 26.6 falls back to highest stable 27.2, skipping symlinked RC 27.3 and beta.
    res = runSelect({ ACTIVE_DEV_DIR: x266.devDir });
    expect(res.exitCode, res.stderr.toString()).toBe(0);
    expect(res.stdout.toString().trim()).toBe(x272.devDir);

    // Active RC falls back to stable 27.2.
    res = runSelect({ ACTIVE_DEV_DIR: `${apps}/Xcode_27.3.app/Contents/Developer` });
    expect(res.exitCode, res.stderr.toString()).toBe(0);
    expect(res.stdout.toString().trim()).toBe(x272.devDir);

    // Explicit old DEVELOPER_DIR fails even when stable 27.2 exists.
    res = runSelect({ DEVELOPER_DIR: x266.devDir });
    expect(res.exitCode).not.toBe(0);
    expect(res.stderr.toString()).toContain("26.6");

    // Xcode 27 with old iOS SDK 26.5 fails.
    res = runSelect({ DEVELOPER_DIR: x270oldSdk.devDir });
    expect(res.exitCode).not.toBe(0);
    expect(res.stderr.toString()).toContain("26.5");

    // Beta/RC-only, old-only, and CommandLineTools-only environments fail clearly.
    const betaOnly = dir + "/BetaOnly";
    mkdirSync(betaOnly, { recursive: true });
    symlinkSync(x273beta.appPath, `${betaOnly}/Xcode-beta.app`);
    symlinkSync(x273rc.appPath, `${betaOnly}/Xcode_27.3.app`);
    res = runSelect({ ACTIVE_DEV_DIR: clt }, betaOnly);
    expect(res.exitCode).not.toBe(0);
    expect(res.stderr.toString()).toContain("No stable Xcode 27+");
    expect(res.stderr.toString()).toContain("CommandLineTools");

    const oldOnly = dir + "/OldOnly";
    mkdirSync(oldOnly, { recursive: true });
    symlinkSync(x266.appPath, `${oldOnly}/Xcode_26.6.app`);
    res = runSelect({ ACTIVE_DEV_DIR: x266.devDir }, oldOnly);
    expect(res.exitCode).not.toBe(0);
    expect(res.stderr.toString()).toContain("26.6");

    // apple-distribution ios fails on old Xcode before touching security or secrets.
    const runDist = (target: string, appsDir = oldOnly) => {
      const cleanEnv: Record<string, string | undefined> = {
        ...process.env,
        PATH: `${bin}:${process.env.PATH}`,
        TMPDIR: dir,
        ACTIVE_DEV_DIR: x266.devDir,
        DEX_XCODE_APPS_DIR: appsDir,
      };
      delete cleanEnv.DEVELOPER_DIR;
      delete cleanEnv.IDENTITY_B64;
      return Bun.spawnSync({ cmd: ["bash", ".mise/scripts/apple-distribution", target], env: cleanEnv });
    };
    res = runDist("ios");
    expect(res.exitCode).not.toBe(0);
    expect(res.stderr.toString()).toContain("No stable Xcode 27+");
    expect(res.stderr.toString()).not.toContain("SECURITY_CALLED");

    // mac and server bypass the iOS 27 check completely and reach the existing keychain step.
    for (const target of ["mac", "server"]) {
      res = runDist(target);
      expect(res.exitCode).not.toBe(0);
      expect(res.stderr.toString()).toContain("SECURITY_CALLED");
      expect(res.stderr.toString()).not.toContain("No stable Xcode 27+");
    }
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("TestFlight checks each signed bundle, framework, actual SDK, and architecture before upload", async () => {
  const { mkdtempSync, rmSync, mkdirSync, writeFileSync } = await import("node:fs");
  const dir = mkdtempSync("/tmp/dex-ipa-");
  const app = dir + "/Dex.app";
  try {
    for (const name of ["NSGoShare", "Widgets"]) {
      mkdirSync(app + "/PlugIns/" + name + ".appex", { recursive: true });
    }
    mkdirSync(app + "/Frameworks/NSGoWidgetKit.framework", { recursive: true });
    const command = (name: string, body: string) => writeFileSync(dir + "/" + name, "#!/bin/bash\n" + body, { mode: 0o755 });
    command("plutil", `bundle="$6"
    case "$2" in
      CFBundleExecutable) echo Binary ;;
      MinimumOSVersion) [[ "$bundle" == *Widgets* || "$bundle" == *NSGoWidgetKit* ]] && echo 15 || echo 17.0 ;;
      DTPlatformName) echo "\${DT_PLATFORM:-iphoneos}" ;;
      DTSDKName) [[ "$bundle" == *NSGoWidgetKit* ]] && exit 1; echo "\${DT_SDK_NAME:-iphoneos27.1}" ;;
      DTPlatformVersion) [[ "$bundle" == *NSGoWidgetKit* ]] && exit 1; echo "\${DT_PLATFORM_VERSION:-27.1}" ;;
      DTXcode) [[ "$bundle" == *NSGoWidgetKit* ]] && exit 1; echo "\${DT_XCODE:-2710}" ;;
      *) exit 1 ;;
    esac`);
    command("xcrun", `case "$1" in
      lipo) echo arm64 arm64e ;;
      vtool)
        platform="\${PLATFORM:-IOS}"
        sdk="\${SDK:-27.1}"
        if [[ "$*" == *NSGoWidgetKit* ]]; then
          printf "platform %s\\nminos 15.0\\nsdk %s\\n" "$platform" "\${FW_SDK:-$sdk}"
        elif [[ "$*" == *Widgets* ]]; then
          printf "platform %s\\nminos 15.0\\nsdk %s\\n" "$platform" "\${WIDGETS_SDK:-$sdk}"
        elif [[ "$*" == *NSGoShare* && "$3" == arm64e ]]; then
          printf "platform %s\\nminos %s\\nsdk %s\\n" "$platform" "\${SHARE:-17}" "\${SHARE_SDK:-$sdk}"
        else
          printf "platform %s\\nminos 17.0.0\\nsdk %s\\n" "$platform" "\${APP_SDK:-$sdk}"
        fi ;;
      *) exit 1 ;;
    esac`);
    command("codesign", '[[ "$*" != *"$INVALID"* ]]');
    const verify = (env: Record<string, string> = {}) => Bun.spawnSync({
      cmd: ["bun", ".mise/scripts/verify-ios.ts", app],
      env: { ...process.env, PATH: dir + ":" + process.env.PATH, INVALID: "none", ...env },
    });
    expect(verify().exitCode).toBe(0);
    // Spoofed plist claiming 27.1 while Mach-O sdk is 26.5 must fail for every bundle.
    for (const [key, label] of [["APP_SDK", "Dex.app"], ["SHARE_SDK", "NSGoShare.appex"], ["WIDGETS_SDK", "Widgets.appex"], ["FW_SDK", "NSGoWidgetKit.framework"]]) {
      const r = verify({ [key]: "26.5" });
      expect(r.exitCode).not.toBe(0);
      expect(r.stderr.toString()).toContain(label);
      expect(r.stderr.toString()).toContain("26.5");
    }
    // Stale plist SDK / platform / Xcode metadata must fail even if binary sdk is 27.1.
    expect(verify({ DT_SDK_NAME: "iphoneos26.5" }).exitCode).not.toBe(0);
    expect(verify({ DT_PLATFORM_VERSION: "26.5" }).exitCode).not.toBe(0);
    const mismatch = verify({ APP_SDK: "27.2" });
    expect(mismatch.exitCode).not.toBe(0);
    expect(mismatch.stderr.toString()).toContain("plist SDK=27.1");
    expect(mismatch.stderr.toString()).toContain("27.2");
    expect(verify({ DT_XCODE: "2660" }).exitCode).not.toBe(0);
    expect(verify({ DT_XCODE: "27100" }).exitCode).not.toBe(0);
    expect(verify({ DT_PLATFORM: "iphonesimulator" }).exitCode).not.toBe(0);
    expect(verify({ PLATFORM: "IOSSIMULATOR" }).exitCode).not.toBe(0);
    // Existing #1020 minimum and codesign checks stay intact.
    expect(verify({ SHARE: "17.1" }).stderr.toString()).toContain("NSGoShare.appex");
    expect(verify({ SHARE: "17.1" }).exitCode).not.toBe(0);
    expect(verify({ SHARE: "unknown" }).exitCode).not.toBe(0);
    expect(verify({ INVALID: "Widgets.appex" }).exitCode).not.toBe(0);
    expect(verify({ INVALID: "NSGoWidgetKit.framework" }).exitCode).not.toBe(0);
    expect(verify({ INVALID: "--deep" }).exitCode).not.toBe(0);
    rmSync(app + "/PlugIns/NSGoShare.appex", { recursive: true });
    expect(verify().exitCode).not.toBe(0);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

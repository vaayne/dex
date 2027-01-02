// Select and validate a stable Xcode 27+ toolchain with an actual iPhoneOS SDK 27+.
// Prints only the resolved Developer directory to stdout so callers can assign DEVELOPER_DIR.
import { execFileSync } from "node:child_process";
import { existsSync, readdirSync, realpathSync, statSync } from "node:fs";
import path from "node:path";

const MIN_IOS_SDK_MAJOR = 27;
const PRERELEASE_APP_RE = /(?:^|[\s._-])(beta\d*|rc\d*|release[\s._-]*candidate\d*|seed\d*|preview\d*)(?:$|[\s._-])/i;
const VERSION_RE = /^(\d+)(?:\.(\d+))?(?:\.(\d+))?$/;

type VersionTuple = [number, number, number];

type ValidationResult =
  | {
    ok: true;
    developerDir: string;
    appPath: string;
    xcodeVersionRaw: string;
    xcodeVersion: VersionTuple;
    xcodeBuild: string;
    sdkVersionRaw: string;
    sdkVersion: VersionTuple;
    sdkPath: string;
  }
  | {
    ok: false;
    developerDir: string;
    reason: string;
  };

function parseVersion(raw: string): VersionTuple | null {
  const match = raw.trim().match(VERSION_RE);
  if (!match) return null;
  return [Number(match[1]), Number(match[2] ?? 0), Number(match[3] ?? 0)];
}

function compareVersionDesc(a: VersionTuple, b: VersionTuple): number {
  for (let i = 0; i < 3; i++) {
    if (a[i] !== b[i]) return b[i] - a[i];
  }
  return 0;
}

function run(command: string, args: string[], env: NodeJS.ProcessEnv): { ok: true; stdout: string } | { ok: false; error: string } {
  try {
    const stdout = execFileSync(command, args, {
      encoding: "utf8",
      env,
      stdio: ["ignore", "pipe", "pipe"],
    }).trim();
    return { ok: true, stdout };
  } catch (err) {
    const e = err as { stderr?: string | Buffer; message?: string };
    const stderr = e.stderr ? String(e.stderr).trim() : "";
    return { ok: false, error: stderr || e.message || String(err) };
  }
}

function isDirectory(target: string): boolean {
  try {
    return statSync(target).isDirectory();
  } catch {
    return false;
  }
}

function normalizeCandidate(rawPath: string): string {
  const trimmed = rawPath.trim().replace(/\/+$/, "");
  if (trimmed.endsWith(".app")) return path.join(trimmed, "Contents", "Developer");
  return trimmed;
}

function validateDeveloperDir(candidateDir: string): ValidationResult {
  const normalized = normalizeCandidate(candidateDir);
  if (!isDirectory(normalized)) {
    return { ok: false, developerDir: normalized, reason: "developer directory does not exist" };
  }
  let resolved: string;
  try {
    resolved = realpathSync(normalized);
  } catch (err) {
    return { ok: false, developerDir: normalized, reason: `cannot resolve path: ${err instanceof Error ? err.message : String(err)}` };
  }
  const suffix = `${path.sep}Contents${path.sep}Developer`;
  if (!resolved.endsWith(`.app${suffix}`)) {
    return { ok: false, developerDir: resolved, reason: "not a full Xcode .app bundle (expected *.app/Contents/Developer)" };
  }
  const appPath = resolved.slice(0, -suffix.length);
  const appName = path.basename(appPath, ".app");
  if (PRERELEASE_APP_RE.test(appName)) {
    return { ok: false, developerDir: resolved, reason: `prerelease Xcode bundle rejected (${path.basename(appPath)})` };
  }

  const env = { ...process.env, DEVELOPER_DIR: resolved };
  const xcodeOut = run("xcodebuild", ["-version"], env);
  if (!xcodeOut.ok) {
    return { ok: false, developerDir: resolved, reason: `xcodebuild -version failed: ${xcodeOut.error}` };
  }
  const lines = xcodeOut.stdout.split(/\r?\n/).map((line) => line.trim()).filter(Boolean);
  const versionMatch = lines[0]?.match(/^Xcode\s+(\d+(?:\.\d+){0,2})$/);
  if (!versionMatch) {
    return { ok: false, developerDir: resolved, reason: `non-stable or unrecognized Xcode version: ${JSON.stringify(lines[0] ?? "")}` };
  }
  const buildMatch = lines[1]?.match(/^Build version\s+([A-Za-z0-9]+)$/);
  if (!buildMatch) {
    return { ok: false, developerDir: resolved, reason: `unrecognized Xcode build version: ${JSON.stringify(lines[1] ?? "")}` };
  }
  const xcodeVersionRaw = versionMatch[1];
  const xcodeVersion = parseVersion(xcodeVersionRaw);
  if (!xcodeVersion) {
    return { ok: false, developerDir: resolved, reason: `invalid Xcode version: ${xcodeVersionRaw}` };
  }
  if (xcodeVersion[0] < MIN_IOS_SDK_MAJOR) {
    return { ok: false, developerDir: resolved, reason: `Xcode ${xcodeVersionRaw} is below required major version ${MIN_IOS_SDK_MAJOR}` };
  }

  const sdkVersionOut = run("xcrun", ["--sdk", "iphoneos", "--show-sdk-version"], env);
  if (!sdkVersionOut.ok) {
    return { ok: false, developerDir: resolved, reason: `iphoneos SDK version check failed: ${sdkVersionOut.error}` };
  }
  const sdkVersionRaw = sdkVersionOut.stdout;
  const sdkVersion = parseVersion(sdkVersionRaw);
  if (!sdkVersion) {
    return { ok: false, developerDir: resolved, reason: `invalid iphoneos SDK version: ${JSON.stringify(sdkVersionRaw)}` };
  }
  if (sdkVersion[0] < MIN_IOS_SDK_MAJOR) {
    return { ok: false, developerDir: resolved, reason: `iphoneos SDK ${sdkVersionRaw} is below required major version ${MIN_IOS_SDK_MAJOR}` };
  }

  const sdkPathOut = run("xcrun", ["--sdk", "iphoneos", "--show-sdk-path"], env);
  if (!sdkPathOut.ok) {
    return { ok: false, developerDir: resolved, reason: `iphoneos SDK path check failed: ${sdkPathOut.error}` };
  }
  if (!isDirectory(sdkPathOut.stdout)) {
    return { ok: false, developerDir: resolved, reason: `iphoneos SDK path does not exist: ${sdkPathOut.stdout}` };
  }

  return {
    ok: true,
    developerDir: resolved,
    appPath,
    xcodeVersionRaw,
    xcodeVersion,
    xcodeBuild: buildMatch[1],
    sdkVersionRaw,
    sdkVersion,
    sdkPath: sdkPathOut.stdout,
  };
}

function failWithDetails(heading: string, failures: Array<{ developerDir: string; reason: string }>): never {
  process.stderr.write(`${heading}\n`);
  for (const failure of failures) {
    process.stderr.write(`  - ${failure.developerDir}: ${failure.reason}\n`);
  }
  process.exit(1);
}

function main() {
  const explicit = process.env.DEVELOPER_DIR?.trim();
  if (explicit) {
    const result = validateDeveloperDir(explicit);
    if (!result.ok) {
      failWithDetails(
        `DEVELOPER_DIR does not provide stable Xcode ${MIN_IOS_SDK_MAJOR}+ with iphoneos SDK ${MIN_IOS_SDK_MAJOR}+.`,
        [result],
      );
    }
    process.stderr.write(`Selected stable Xcode ${result.xcodeVersionRaw} (${result.xcodeBuild}), iphoneos SDK ${result.sdkVersionRaw} at ${result.developerDir}\n`);
    process.stdout.write(`${result.developerDir}\n`);
    return;
  }

  const failures: Array<{ developerDir: string; reason: string }> = [];
  const seen = new Set<string>();

  const activeOut = run("xcode-select", ["-p"], process.env);
  if (activeOut.ok && activeOut.stdout) {
    const result = validateDeveloperDir(activeOut.stdout);
    seen.add(result.developerDir);
    if (result.ok) {
      process.stderr.write(`Selected stable Xcode ${result.xcodeVersionRaw} (${result.xcodeBuild}), iphoneos SDK ${result.sdkVersionRaw} at ${result.developerDir}\n`);
      process.stdout.write(`${result.developerDir}\n`);
      return;
    }
    failures.push(result);
  } else {
    failures.push({
      developerDir: "xcode-select -p",
      reason: activeOut.ok ? "returned an empty path" : activeOut.error,
    });
  }

  const appsDir = process.env.DEX_XCODE_APPS_DIR?.trim() || "/Applications";
  const validCandidates: Array<Extract<ValidationResult, { ok: true }>> = [];
  if (existsSync(appsDir) && isDirectory(appsDir)) {
    for (const entry of readdirSync(appsDir)) {
      if (!entry.startsWith("Xcode") || !entry.endsWith(".app")) continue;
      const developerDir = path.join(appsDir, entry, "Contents", "Developer");
      if (!isDirectory(developerDir)) continue;
      let resolved: string;
      try {
        resolved = realpathSync(developerDir);
      } catch (err) {
        failures.push({
          developerDir,
          reason: `cannot resolve path: ${err instanceof Error ? err.message : String(err)}`,
        });
        continue;
      }
      if (seen.has(resolved)) continue;
      seen.add(resolved);
      const result = validateDeveloperDir(resolved);
      if (result.ok) validCandidates.push(result);
      else failures.push(result);
    }
  } else {
    failures.push({ developerDir: appsDir, reason: "applications directory does not exist" });
  }

  if (validCandidates.length === 0) {
    failWithDetails(
      `No stable Xcode ${MIN_IOS_SDK_MAJOR}+ with actual iphoneos SDK ${MIN_IOS_SDK_MAJOR}+ found.`,
      failures,
    );
  }

  validCandidates.sort((a, b) =>
    compareVersionDesc(a.sdkVersion, b.sdkVersion) ||
    compareVersionDesc(a.xcodeVersion, b.xcodeVersion) ||
    a.developerDir.localeCompare(b.developerDir)
  );
  const selected = validCandidates[0];
  process.stderr.write(`Selected stable Xcode ${selected.xcodeVersionRaw} (${selected.xcodeBuild}), iphoneos SDK ${selected.sdkVersionRaw} at ${selected.developerDir}\n`);
  process.stdout.write(`${selected.developerDir}\n`);
}

main();

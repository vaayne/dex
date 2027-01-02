// Inspect the signed payload in place. Each extension can have its own minimum,
// and every Mach-O slice must be compiled for iPhoneOS with SDK 27 or later.
import { execFileSync } from "node:child_process";
import { existsSync, readdirSync, statSync } from "node:fs";
import path from "node:path";

const MIN_IOS_SDK_MAJOR = 27;

function read(command: string, ...args: string[]) {
  return execFileSync(command, args, { encoding: "utf8" }).trim();
}

function parseVersion(value: string): [number, number, number] {
  if (!/^\d+(\.\d+){0,2}$/.test(value)) throw new Error("Invalid iOS version: " + value);
  const [major, minor = 0, patch = 0] = value.split(".").map(Number);
  return [major, minor, patch];
}

function normalizeVersion(value: string) {
  return parseVersion(value).join(".");
}

function readPlist(bundle: string, key: string) {
  try {
    return read("plutil", "-extract", key, "raw", "-o", "-", bundle + "/Info.plist");
  } catch (err) {
    throw new Error(`${bundle}: missing or unreadable Info.plist key ${key}: ${err instanceof Error ? err.message : String(err)}`);
  }
}

function verifyBinary(bundle: string, binary: string, minimum: string, expectedSdk: string | null) {
  const architectures = read("xcrun", "lipo", "-archs", binary);
  if (!architectures) throw new Error("No architectures in " + binary);
  const normalizedMin = normalizeVersion(minimum);
  const normalizedExpectedSdk = expectedSdk ? normalizeVersion(expectedSdk) : null;
  const sdks = new Set<string>();
  const archList = architectures.split(/\s+/);
  for (const arch of archList) {
    const build = read("xcrun", "vtool", "-arch", arch, "-show-build", binary);
    const platforms = [...build.matchAll(/^\s*platform\s+(\S+)\s*$/gm)];
    if (platforms.length !== 1 || platforms[0][1] !== "IOS") {
      throw new Error(`${binary} (${arch}): expected platform=IOS, got ${platforms.map(m => m[1])}`);
    }
    const minosValues = [...build.matchAll(/^\s*minos\s+(\S+)\s*$/gm)];
    if (minosValues.length !== 1 || normalizeVersion(minosValues[0][1]) !== normalizedMin) {
      throw new Error(`${binary} (${arch}): MinimumOSVersion=${minimum}, minos=${minosValues.map(m => m[1])}`);
    }
    const sdkValues = [...build.matchAll(/^\s*sdk\s+(\S+)\s*$/gm)];
    if (sdkValues.length !== 1) {
      throw new Error(`${binary} (${arch}): expected single sdk field, got ${sdkValues.map(m => m[1])}`);
    }
    const actualSdk = sdkValues[0][1];
    const [sdkMajor] = parseVersion(actualSdk);
    if (sdkMajor < MIN_IOS_SDK_MAJOR) {
      throw new Error(`${binary} (${arch}): compiled sdk=${actualSdk} is below required iOS SDK ${MIN_IOS_SDK_MAJOR}`);
    }
    const normalizedActualSdk = normalizeVersion(actualSdk);
    if (normalizedExpectedSdk && normalizedActualSdk !== normalizedExpectedSdk) {
      throw new Error(`${binary} (${arch}): plist SDK=${expectedSdk}, compiled sdk=${actualSdk}`);
    }
    sdks.add(actualSdk);
  }
  return { archList, sdks: [...sdks] };
}

function isDirectory(target: string) {
  try {
    return statSync(target).isDirectory();
  } catch {
    return false;
  }
}

const app = Bun.argv[2];
if (!app) throw new Error("Usage: bun .mise/scripts/verify-ios.ts <path/to/Dex.app>");
if (!isDirectory(app)) throw new Error("Missing bundle: " + app);

for (const bundle of [app, app + "/PlugIns/NSGoShare.appex", app + "/PlugIns/Widgets.appex"]) {
  if (!isDirectory(bundle)) throw new Error("Missing bundle: " + bundle);
  const binary = bundle + "/" + readPlist(bundle, "CFBundleExecutable");
  const minimum = readPlist(bundle, "MinimumOSVersion");
  const platformName = readPlist(bundle, "DTPlatformName");
  if (platformName !== "iphoneos") {
    throw new Error(`${bundle}: expected DTPlatformName=iphoneos, got ${platformName}`);
  }
  const sdkName = readPlist(bundle, "DTSDKName");
  const sdkNameMatch = sdkName.match(/^iphoneos(\d+(?:\.\d+){0,2})$/);
  if (!sdkNameMatch) {
    throw new Error(`${bundle}: expected DTSDKName=iphoneos<version>, got ${sdkName}`);
  }
  const plistSdk = sdkNameMatch[1];
  const [plistSdkMajor] = parseVersion(plistSdk);
  if (plistSdkMajor < MIN_IOS_SDK_MAJOR) {
    throw new Error(`${bundle}: DTSDKName=${sdkName} is below required iOS SDK ${MIN_IOS_SDK_MAJOR}`);
  }
  const platformVersion = readPlist(bundle, "DTPlatformVersion");
  if (normalizeVersion(platformVersion) !== normalizeVersion(plistSdk)) {
    throw new Error(`${bundle}: DTPlatformVersion=${platformVersion} does not match DTSDKName=${sdkName}`);
  }
  const dtXcode = readPlist(bundle, "DTXcode");
  // NSGo encodes DTXcode as 4 digits: two-digit major plus one-digit minor and patch (for example 2710 or 2730).
  if (!/^\d{4}$/.test(dtXcode) || Number(dtXcode.slice(0, 2)) < MIN_IOS_SDK_MAJOR) {
    throw new Error(`${bundle}: DTXcode=${dtXcode} is invalid or below required Xcode ${MIN_IOS_SDK_MAJOR}`);
  }
  const { archList, sdks } = verifyBinary(bundle, binary, minimum, plistSdk);
  read("codesign", "--verify", ...(bundle === app ? ["--deep"] : []), "--strict", bundle);
  console.log(`verified ${path.basename(bundle)} (${archList.join(",")}): minos=${minimum}, sdk=${sdks.join(",")}, DTSDKName=${sdkName}, DTXcode=${dtXcode}`);
}

// NSGo omits DTSDKName/DTXcode on NSGoWidgetKit.framework/Info.plist, so check platform, minos, Mach-O sdk, and signature.
const frameworksDir = app + "/Frameworks";
if (existsSync(frameworksDir) && isDirectory(frameworksDir)) {
  for (const entry of readdirSync(frameworksDir).sort()) {
    if (!entry.endsWith(".framework")) continue;
    const framework = path.join(frameworksDir, entry);
    if (!isDirectory(framework)) continue;
    const binary = framework + "/" + readPlist(framework, "CFBundleExecutable");
    const minimum = readPlist(framework, "MinimumOSVersion");
    const platformName = readPlist(framework, "DTPlatformName");
    if (platformName !== "iphoneos") {
      throw new Error(`${framework}: expected DTPlatformName=iphoneos, got ${platformName}`);
    }
    const { archList, sdks } = verifyBinary(framework, binary, minimum, null);
    read("codesign", "--verify", "--strict", framework);
    console.log(`verified ${entry} (${archList.join(",")}): minos=${minimum}, sdk=${sdks.join(",")}, DTPlatformName=${platformName}`);
  }
}

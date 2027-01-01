// Inspect the signed payload in place. Each extension can have its own minimum.
import { execFileSync } from "node:child_process";
import { statSync } from "node:fs";

function read(command: string, ...args: string[]) {
  return execFileSync(command, args, { encoding: "utf8" }).trim();
}

function version(value: string) {
  if (!/^\d+(\.\d+){0,2}$/.test(value)) throw new Error("Invalid iOS version: " + value);
  const [major, minor = 0, patch = 0] = value.split(".").map(Number);
  return [major, minor, patch].join(".");
}

const app = Bun.argv[2];
for (const bundle of [app, app + "/PlugIns/NSGoShare.appex", app + "/PlugIns/Widgets.appex"]) {
  if (!statSync(bundle).isDirectory()) throw new Error("Missing bundle: " + bundle);
  const plist = (key: string) => read("plutil", "-extract", key, "raw", "-o", "-", bundle + "/Info.plist");
  const binary = bundle + "/" + plist("CFBundleExecutable");
  const minimum = plist("MinimumOSVersion");
  const architectures = read("xcrun", "lipo", "-archs", binary);
  if (!architectures) throw new Error("No architectures in " + binary);
  for (const arch of architectures.split(/\s+/)) {
    const build = read("xcrun", "vtool", "-arch", arch, "-show-build", binary);
    const values = [...build.matchAll(/^\s*minos\s+(\S+)\s*$/gm)];
    if (values.length !== 1 || version(values[0][1]) !== version(minimum)) {
      throw new Error(`${binary} (${arch}): MinimumOSVersion=${minimum}, minos=${values.map(m => m[1])}`);
    }
  }
  read("codesign", "--verify", ...(bundle === app ? ["--deep"] : []), "--strict", bundle);
}

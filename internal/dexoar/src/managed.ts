import { execFile } from "node:child_process";
import { createHash } from "node:crypto";
import {
  accessSync,
  constants,
  statSync,
  existsSync,
  lstatSync,
  readFileSync,
  realpathSync,
  unlinkSync,
} from "node:fs";
import { homedir } from "node:os";
import path from "node:path";
import { promisify } from "node:util";

// OAR 0.159.1 shared/install-managed-paths.js. A changed layout needs manual removal.
const packages = new Map([
  ["bottega", "@botiverse/bottega"],
  ["codebuddy", "@tencent-ai/codebuddy-code"],
  ["dsh", "@deepseek-ai/dsh"],
  ["pi", "@earendil-works/pi-coding-agent"],
]);

export function writesSharedPrefix(id: string, method: string) {
  return (
    packages.has(id) && ["runtime.install", "runtime.upgrade", "runtime.uninstall"].includes(method)
  );
}

function identity(file: string) {
  const stat = lstatSync(file, { bigint: true });
  return [file, stat.dev, stat.ino, stat.ctimeNs, stat.size].map(String);
}

// Match OAR 0.159.1 shared/installation-cache.js. A shim can switch copies
// without a change to its own file or the reported version.
const shimDirectory = /[\\/](?:shims|\.?volta[\\/]bin)[\\/][^\\/]+$/iu;
const shimBinary = /^(?:volta-shim|mise|rtx|asdf)(?:\.exe)?$/iu;

export function executableTarget(id: string, command: string, version?: string) {
  try {
    const file = realpathSync.native(command);
    if (
      shimDirectory.test(command) ||
      shimDirectory.test(file) ||
      shimBinary.test(path.basename(file))
    )
      return { source: "shim" };
    const target = createHash("sha256")
      .update(JSON.stringify([id, version, identity(command), identity(file)]))
      .digest("hex");
    return { source: "external", target };
  } catch {
    return { source: "external" };
  }
}

async function findNpm() {
  for (const dir of (process.env.PATH ?? "").split(path.delimiter)) {
    if (!path.isAbsolute(dir)) continue;
    const npm = path.join(dir, "npm");
    try {
      accessSync(npm, constants.X_OK);
      if (!statSync(npm).isFile()) continue;
      const { stdout } = await promisify(execFile)(npm, ["--version"], { timeout: 3000 });
      if (/^\d+\.\d+\.\d+/.test(stdout.trim())) return npm;
    } catch {
      // Continue to the next PATH entry.
    }
  }
}

export async function managedPackage(id: string, command: string) {
  const name = packages.get(id);
  if (!name || process.platform === "win32") return;
  const xdg = process.env.XDG_DATA_HOME;
  const data = xdg && path.isAbsolute(xdg) ? xdg : path.join(homedir(), ".local/share");
  const root = path.resolve(process.env.OAR_DATA_DIR || path.join(data, "oar"), "npm");
  const launcher = path.join(root, "bin", id);
  if (command !== launcher) return;
  const npm = await findNpm();
  const prefix = path.join(root, "packages");
  const link = path.join(prefix, "bin", id);
  const dir = path.join(prefix, "lib/node_modules", name);
  try {
    if ([launcher, dir, path.dirname(link)].some((p) => realpathSync(p) !== p)) return;
    const stat = lstatSync(launcher);
    if (!stat.isFile() || stat.size > 4096 || !lstatSync(link).isSymbolicLink()) return;
    const script = readFileSync(launcher, "utf8");
    if (
      !/^#!\/bin\/sh\nPATH='[^'\n]+'\$\{PATH:\+":\$PATH"\}\nexport PATH\n/.test(script) ||
      script.split("\n").length !== 5 ||
      !script.endsWith("exec '" + link + '\' "$@"\n')
    )
      return;
    const metadata = path.join(dir, "package.json");
    if (!lstatSync(metadata).isFile()) return;
    const manifest = JSON.parse(readFileSync(metadata, "utf8"));
    const bin = typeof manifest.bin === "string" ? manifest.bin : manifest.bin?.[id];
    const entry = realpathSync(link);
    if (
      manifest.name !== name ||
      !bin ||
      !entry.startsWith(dir + "/") ||
      entry !== path.resolve(dir, bin)
    )
      return;
    const target = createHash("sha256")
      .update(
        JSON.stringify([
          script,
          manifest.version,
          ...[launcher, link, dir, metadata, entry].map(identity),
        ]),
      )
      .digest("hex");
    if (!npm) return { target, remove: undefined };
    return {
      target,
      async remove() {
        await promisify(execFile)(
          npm,
          ["uninstall", "--global", "--ignore-scripts", "--offline", "--prefix", prefix, name],
          { timeout: 120000 },
        );
        if (
          existsSync(dir) ||
          lstatSync(link, { throwIfNoEntry: false }) ||
          lstatSync(launcher).ino !== stat.ino ||
          readFileSync(launcher, "utf8") !== script
        )
          throw new Error("Cannot verify npm removal");
        unlinkSync(launcher);
      },
    };
  } catch {
    return;
  }
}
